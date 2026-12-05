#!/usr/bin/env node

/**
 * i18n 死键批量清理工具
 *
 * 功能: 自动在所有 locale 目录的 <namespace>.ts 里删除指定的死键
 *
 * 用法:
 *   node batch-delete-dead-keys.mjs <dead-key-1> <dead-key-2> ...      # 演练（默认，不写盘）
 *   node batch-delete-dead-keys.mjs --apply <dead-key-1> ...            # 真删
 *
 * ── 2026-12-05（12h 修订审计轮 · P0-2）三处修正 ──────────────────────────
 * ① 语种表从硬编码改成【目录枚举】：
 *    旧形态 LANGUAGES = ['zh-CN','en','ja','ko','es','fr','de','ar']，
 *    而真实目录是 zh-CN / zh-TW / en-US / ja-JP / es-ES / fr-FR / de-DE / ar-SA
 *    ⇒ 8 个里 7 个路径不存在 ⇒ **只删了 zh-CN 一个语种** ⇒ 键集分裂
 *    （而且「破坏性写入已经落地」才由 deletedCount !== LANGUAGES.length 兜底发现）。
 *    ⇒ 现在从 locales/ 目录枚举 ⇒ 不会再漂移；且【枚举结果必须是 8 个】才有资格跑。
 * ② 「验证死键未被引用」此前【恒真】：
 *    旧形态在 .mjs（ESM）里写 `const { execSync } = require('child_process')`
 *    ⇒ 抛 ReferenceError ⇒ 被 catch 吞掉 ⇒ 直接 `return true`
 *    ⇒ 这道安全校验【永远通过】⇒ 删掉一个还在用的键也不会拦。
 *    ⇒ 现在改成顶层 `import { execSync } from 'node:child_process'`
 *      且 grep 的「不是未找到」的错误**不许**当成「未引用」。
 * ③ 无演练模式 ⇒ 直接写盘。
 *    ⇒ 现在默认【只演练不写盘】，要真删必须显式 --apply。
 *
 * ── 2026-12-05（并发车道踩坑回补 · P0-2 续）四处修正 ──────────────────────
 * 实测事故：并发车道在本脚本里加了「nested key 删除」能力后，
 *   用「按 leaf 名全文件匹配」的正则删键 ⇒ **同名 leaf 的兄弟路径被连坐**。
 *   证据：web/src/locales/en-US/common.ts 里同时存在
 *     顶层 `clear`、`button.clear`、`terms.clear` 三个 leaf；
 *     删掉任意一个 ⇒ 正则把三个一起删 ⇒ 41 个**仍被源码引用**的活键被删
 *     （i18n 门实测：missing 从基线 0 涨到 41，localeKeyParity 硬闸 17 条红）。
 *   ⇒ ④【父路径限定删除】：嵌套键只在【它自己的父对象块内】删，不再连坐兄弟路径。
 *   ⇒ ⑤【尾逗号处理】：删块内最后一条时，把前一条的尾逗号去掉 ⇒ 不产生悬空逗号
 *      （旧形态留下悬空逗号 ⇒ 语法坏 ⇒ 车道只能手工补「修复routingAudit.ts语法错误」）。
 *   ⇒ ⑥【删后语法自检】：用 TypeScript 解析器查 parseDiagnostics（不执行代码）
 *      ⇒ 语法坏 ⇒ 判红 ⇒ 不写盘。
 *   ⇒ ⑦【越界守卫（fail-closed）】：删前删后各解析一次「键路径集合」，
 *      被删的键路径集合【必须恰好等于】请求的那一条 ⇒ 多删一条就判红、不写盘。
 *      ★ 这条是 ④⑤ 的牙齿：把 ④ 改回「按 leaf 全文件匹配」，本守卫立刻红。
 */

import fs from 'fs';
import path from 'path';
import { fileURLToPath, pathToFileURL } from 'url';
import { createRequire } from 'node:module';
import { execFileSync } from 'node:child_process';

const __dirname = path.dirname(fileURLToPath(import.meta.url));
// ★ 2026-12-05（12h 修订审计轮 · P0-2）④ 路径修正：
//   本脚本住在 web/scripts/ ⇒ src 在【../src】、不是 ../../src
//   ⇒ 旧形态的 '../../src/locales' 解析到 <repo>/src/locales（不存在）
//   ⇒ 工具从落地起就没找到过任何 locale 目录 ⇒ 一次也没真正删过键。
const LOCALES_PATH = path.join(__dirname, '../src/locales');
const SRC_PATH = path.join(__dirname, '../src');

/**
 * 真实语种目录（从磁盘枚举，不硬编码 ⇒ 不会再与真实布局漂移）。
 *
 * ★ 不在模块顶层做「退出」动作：本模块会被门测试 import，
 *   顶层 process.exit 会把 vitest worker 一起带走 ⇒ 量具自身失效。
 *   目录缺失 / 语种数不足的守门放在 main() 里。
 */
function listLocaleDirs() {
  if (!fs.existsSync(LOCALES_PATH)) {
    throw new Error(`找不到 locale 目录: ${LOCALES_PATH}`);
  }
  return fs
    .readdirSync(LOCALES_PATH, { withFileTypes: true })
    .filter((e) => e.isDirectory())
    .map((e) => e.name)
    .sort();
}

const LANGUAGES = listLocaleDirs();

/**
 * 解析 "namespace.keyName" 格式
 */
function parseDeadKey(deadKeyStr) {
  const [namespace, ...keyParts] = deadKeyStr.split('.');
  if (!namespace || keyParts.length === 0) {
    console.error(`❌ 无效格式: "${deadKeyStr}"，应为 "namespace.keyName"`);
    process.exit(1);
  }
  return { namespace, key: keyParts.join('.') };
}

/**
 * 验证死键在源码中确实未被使用。
 *
 * ★ 旧形态在这里【恒真】（ESM 里用 require ⇒ ReferenceError ⇒ 被 catch 吞掉 ⇒ return true）
 *   ⇒ 现在：grep 的「不是未找到」的错误**一律判失败**，不许当成「未引用」。
 * ★ 旧形态的 grep 只认 `t('ns.key')` 单引号形态 ⇒ 漏掉 `t("ns.key")` / 模板串 / `$t(...)`
 *   ⇒ 现在三种引号形态都认。
 */
function verifyKeyNotInUse(namespace, key) {
  // key 里可能有正则元字符 ⇒ 先转义。
  const esc = key.replace(/[.*+?^${}()|[\]\\]/g, '\\$&');
  const nsEsc = namespace.replace(/[.*+?^${}()|[\]\\]/g, '\\$&');
  // t('ns.key') / t("ns.key") / t(`ns.key`) / $t('ns.key') —— 四种形态都算「在用」。
  const callRe = `(\\$?t)\\s*\\(\\s*['"\`]${nsEsc}\\.${esc}['"\`]`;
  // ★ 用 execFileSync + argv（不经 shell）⇒ 模式里的反引号/引号不会被 shell 解释，
  //   key 里的 shell 元字符也不会变成命令注入面。
  const args = [
    '-rE',
    callRe,
    '--include=*.ts',
    '--include=*.tsx',
    '--include=*.vue',
    '--include=*.js',
    SRC_PATH,
  ];
  let result = '';
  try {
    result = execFileSync('grep', args, { encoding: 'utf-8', stdio: ['ignore', 'pipe', 'pipe'] });
  } catch (e) {
    // grep：0=有命中；1=无命中；其它＝grep 自己出错了。
    const status = e && typeof e.status === 'number' ? e.status : null;
    if (status === 1) {
      return true; // 确实没引用
    }
    console.error(`❌ 引用检查失败（grep 退出码 ${status}）⇒ 不敢断言「未被引用」`);
    console.error(String(e.stderr || e.message || e).slice(0, 300));
    process.exit(1);
  }
  if (result && result.trim()) {
    console.warn(`⚠️  警告: "${namespace}.${key}" 仍在源码中被引用:`);
    console.warn(result.split('\n').slice(0, 10).join('\n'));
    return false;
  }
  return true;
}

/* ──────────────────────────────────────────────────────────────────────────
 * 下面的结构解析工具：按【键路径】而不是按【leaf 名】定位条目。
 * ────────────────────────────────────────────────────────────────────────── */

/** 键名允许的字符：不含 '.'（避免与路径分隔符混淆 ⇒ 路径无歧义）。 */
const KEY_NAME_RE = /^[A-Za-z0-9_-]+$/;

/**
 * 计算一行里「花括号净增量」，忽略字符串字面量里的括号。
 * （locale 文件里字符串值偶尔含 '{' / '}'，不排除会把深度算错。）
 */
function braceDelta(line) {
  let delta = 0;
  let quote = null;
  for (let i = 0; i < line.length; i++) {
    const ch = line[i];
    if (quote) {
      if (ch === '\\') {
        i++;
        continue;
      }
      if (ch === quote) quote = null;
      continue;
    }
    if (ch === '"' || ch === "'" || ch === '`') {
      quote = ch;
      continue;
    }
    if (ch === '{') delta++;
    else if (ch === '}') delta--;
  }
  return delta;
}

/** 一行是不是「键定义行」？返回键名或 null（注释行 / 非键行 → null）。 */
function keyNameOfLine(line) {
  const trimmed = line.trim();
  if (!trimmed || trimmed.startsWith('//') || trimmed.startsWith('*')) return null;
  const m = line.match(/^\s*['"]?([A-Za-z0-9_-]+)['"]?\s*:/);
  if (!m) return null;
  return m[1];
}

/**
 * 解析 locale 文件 ⇒ 键路径集合。
 *
 * 返回 Map<keyPath, { line, isObject }>：
 *   keyPath 形如 'button.clear'（顶层键就是 'clear'）；
 *   isObject=true 表示该键的值是对象字面量（有自己的块）。
 */
function parseLocaleKeyPaths(content) {
  const lines = content.split('\n');
  const entries = new Map();
  const stack = []; // { key, depth }：当前打开的对象
  const depths = []; // depths[i] = 第 i 行【开始时】已打开的花括号数
  let depth = 0;

  for (let i = 0; i < lines.length; i++) {
    const line = lines[i];
    depths.push(depth);
    const key = keyNameOfLine(line);
    if (key && KEY_NAME_RE.test(key)) {
      const prefix = stack.map((s) => s.key);
      const path = prefix.concat(key).join('.');
      // 值是不是对象字面量？
      const afterColon = line.slice(line.indexOf(':') + 1).trim();
      const isObject = afterColon.startsWith('{');
      if (!entries.has(path)) {
        entries.set(path, { line: i, isObject, depth });
      }
      if (isObject) {
        // 对象的深度：这一行之后（计入本行开括号）
        stack.push({ key, depth: depth + braceDelta(line) });
      }
    }
    depth += braceDelta(line);
    while (stack.length && depth < stack[stack.length - 1].depth) {
      stack.pop();
    }
  }

  return { lines, entries, depths };
}

/** 找到 root 对象（export default {）所在行。 */
function findRootLine(lines) {
  for (let i = 0; i < lines.length; i++) {
    if (/export\s+default\s*\{/.test(lines[i])) return i;
  }
  return -1;
}

/**
 * 从 startLine 起做括号深度扫描，返回该对象闭合所在行号；找不到 ⇒ -1。
 */
function findBlockEnd(lines, startLine) {
  let depth = 0;
  for (let i = startLine; i < lines.length; i++) {
    depth += braceDelta(lines[i]);
    if (depth === 0 && i > startLine) return i;
    if (depth === 0 && i === startLine) return i; // 同行闭合（极少见）
  }
  return -1;
}

/**
 * ★ 删后语法自检：用 TypeScript 解析器查 parseDiagnostics（**只解析、不执行**）。
 *   解析器不可用时 ⇒ 返回 { checked:false }（不冒充通过，也不冒充失败）。
 */
function syntaxCheck(filePath, content) {
  let ts;
  try {
    const require = createRequire(import.meta.url);
    ts = require('typescript');
  } catch (e) {
    return { checked: false, ok: true, reason: `typescript 不可用（${e.message}）` };
  }
  const sf = ts.createSourceFile(filePath, content, ts.ScriptTarget.Latest, true);
  const diags = sf.parseDiagnostics || [];
  if (diags.length === 0) return { checked: true, ok: true };
  const first = diags[0];
  const pos = first.start ?? 0;
  const { line, character } = sf.getLineAndCharacterOfPosition(pos);
  return {
    checked: true,
    ok: false,
    reason: `语法错误 ${filePath}:${line + 1}:${character + 1} — ${ts.flattenDiagnosticMessageText(first.messageText, ' ')}`,
  };
}

/**
 * 从 locale 文件内容里删除【且只删除】指定键路径。
 *
 * ★ 父路径限定：嵌套键只在它自己的父对象块里定位；
 *   同名 leaf 出现在别的父对象下 ⇒ 一律不碰（这是并发车道踩的坑）。
 *
 * 返回 { changed, content, removedPaths, reason }。
 */
function deleteKeyPathFromContent(content, keyPath) {
  const { lines, entries, depths } = parseLocaleKeyPaths(content);
  const parts = keyPath.split('.').filter(Boolean);
  if (parts.length === 0) {
    return { changed: false, content, removedPaths: [], reason: '空键路径' };
  }
  const leaf = parts[parts.length - 1];
  const parentPath = parts.slice(0, -1).join('.');

  // ① 定出搜索区间：有父路径 ⇒ 只在父对象块内；无父路径 ⇒ 整个 root 对象内。
  //    ★ 区间只是「行范围」；真正定位靠【深度】—— 区间内同名的**嵌套** leaf
  //      不算命中（否则删顶层 clear 会把 button.clear 一并算进来）。
  let searchFrom;
  let searchTo;
  let expectedDepth;
  if (parentPath) {
    const parentEntry = entries.get(parentPath);
    if (!parentEntry) {
      return { changed: false, content, removedPaths: [], reason: `父路径不存在: ${parentPath}` };
    }
    if (!parentEntry.isObject) {
      return { changed: false, content, removedPaths: [], reason: `父路径不是对象: ${parentPath}` };
    }
    const end = findBlockEnd(lines, parentEntry.line);
    if (end < 0) {
      return { changed: false, content, removedPaths: [], reason: `父对象块未闭合: ${parentPath}` };
    }
    searchFrom = parentEntry.line + 1;
    searchTo = end; // 闭合行本身不含条目
    expectedDepth = parentEntry.depth + 1;
  } else {
    const rootLine = findRootLine(lines);
    if (rootLine < 0) {
      return { changed: false, content, removedPaths: [], reason: '找不到 export default {' };
    }
    const end = findBlockEnd(lines, rootLine);
    if (end < 0) {
      return { changed: false, content, removedPaths: [], reason: 'root 对象未闭合' };
    }
    searchFrom = rootLine + 1;
    searchTo = end;
    expectedDepth = depths[rootLine] + 1;
  }

  // ② 区间内找 leaf 定义行（只看【同一深度】上的直接子级）。
  //    entryLines = 该块的【全部直接子级】定义行（尾逗号处理要用它定位前一条）。
  const entryLines = [];
  for (let i = searchFrom; i < searchTo; i++) {
    if (keyNameOfLine(lines[i]) === null) continue;
    if (depths[i] !== expectedDepth) continue;
    entryLines.push(i);
  }
  const defLines = entryLines.filter((i) => keyNameOfLine(lines[i]) === leaf);
  if (defLines.length === 0) {
    return { changed: false, content, removedPaths: [], reason: '未找到该键' };
  }
  if (defLines.length > 1) {
    return {
      changed: false,
      content,
      removedPaths: [],
      reason: `块内匹配到 ${defLines.length} 条同名 leaf（${leaf}）⇒ 歧义，拒绝执行`,
    };
  }

  const idx = defLines[0];
  const wasLastInBlock = entryLines[entryLines.length - 1] === idx;

  const newLines = lines.slice();
  newLines.splice(idx, 1);

  // ③ 尾逗号处理：删的是块内最后一条 ⇒ 前一条的尾逗号要摘掉（否则语法坏）。
  if (wasLastInBlock) {
    const prevIdx = entryLines[entryLines.length - 2];
    if (prevIdx !== undefined) {
      newLines[prevIdx] = newLines[prevIdx].replace(/,(\s*)$/, '$1');
    }
  }

  const newContent = newLines.join('\n');

  // ④ 越界守卫：被删的键路径集合必须【恰好】等于请求的那一条。
  const before = new Set(parseLocaleKeyPaths(content).entries.keys());
  const after = new Set(parseLocaleKeyPaths(newContent).entries.keys());
  const removedPaths = [...before].filter((k) => !after.has(k)).sort();
  const expected = [keyPath].sort();
  if (removedPaths.length !== expected.length || removedPaths.join('|') !== expected.join('|')) {
    return {
      changed: false,
      content,
      removedPaths,
      reason:
        `越界删除：实际被删 ${removedPaths.length} 条键路径（${removedPaths.join(', ') || '无'}）` +
        `，请求只有 ${expected.length} 条（${expected.join(', ')}）⇒ 拒绝写盘`,
    };
  }

  return { changed: true, content: newContent, removedPaths, reason: '' };
}

/**
 * 从单个locale文件中删除键（按键路径；父路径限定 + 越界守卫 + 语法自检）。
 */
function deleteKeyFromLocale(filePath, namespace, key, apply) {
  if (!fs.existsSync(filePath)) {
    console.warn(`⚠️  文件不存在: ${filePath}`);
    return false;
  }

  try {
    const original = fs.readFileSync(filePath, 'utf-8');
    const result = deleteKeyPathFromContent(original, key);

    if (!result.changed) {
      if (result.reason && !result.reason.startsWith('未找到')) {
        console.warn(`  ⚠️  ${filePath}：${result.reason}`);
      }
      return false;
    }

    // ⑤ 语法自检：语法坏 ⇒ 判红 ⇒ 不写盘。
    const syn = syntaxCheck(filePath, result.content);
    if (syn.checked && !syn.ok) {
      console.error(`  ❌ 语法自检失败 ⇒ 不写盘：${syn.reason}`);
      return false;
    }

    if (apply) {
      fs.writeFileSync(filePath, result.content, 'utf-8');
    }
    return true;
  } catch (e) {
    console.error(`❌ 处理文件时出错 ${filePath}: ${e.message}`);
    return false;
  }
}

/**
 * 主函数
 */
async function main() {
  // 键集分裂的守门：少于 8 个语种 ⇒ 不许跑（否则又是"只删了一部分"）。
  if (LANGUAGES.length < 8) {
    console.error(
      `❌ 只枚举到 ${LANGUAGES.length} 个 locale 目录（${LANGUAGES.join(', ')}）` +
        ` ⇒ 预期 8 个 ⇒ 拒绝执行（避免再次只改一部分语种）`
    );
    process.exit(1);
  }

  const argv = process.argv.slice(2);
  const apply = argv.includes('--apply');
  const deadKeys = argv.filter((a) => a !== '--apply');

  if (deadKeys.length === 0) {
    console.log('💡 用法: node batch-delete-dead-keys.mjs [--apply] <dead-key-1> <dead-key-2> ...');
    console.log('');
    console.log('   不加 --apply ⇒ 只演练、不写盘（默认）');
    console.log('   加 --apply   ⇒ 真删');
    console.log('');
    console.log(`当前 locale 目录（枚举得到，共 ${LANGUAGES.length} 个）：${LANGUAGES.join(', ')}`);
    process.exit(1);
  }

  console.log(
    `🚀 批量清理 ${deadKeys.length} 个死键（${apply ? '★ 真删 --apply' : '演练模式，不写盘'}）...\n`
  );
  console.log(`   locale 目录（枚举得到，共 ${LANGUAGES.length} 个）：${LANGUAGES.join(', ')}\n`);

  let successCount = 0;
  let skipCount = 0;

  for (const deadKeyStr of deadKeys) {
    console.log(`\n📌 处理: ${deadKeyStr}`);

    const { namespace, key } = parseDeadKey(deadKeyStr);

    // 步骤1: 验证键不在使用
    console.log('  步骤1: 验证键未被引用...');
    if (!verifyKeyNotInUse(namespace, key)) {
      console.log(`  ❌ 跳过: 该键仍被引用`);
      skipCount++;
      continue;
    }
    console.log('  ✅ 验证通过');

    // 步骤2: 从各语种locale文件中删除
    console.log(`  步骤2: 从 ${LANGUAGES.length} 个语种文件中删除...`);
    let deletedCount = 0;

    for (const lang of LANGUAGES) {
      const localeFile = path.join(LOCALES_PATH, lang, `${namespace}.ts`);
      const deleted = deleteKeyFromLocale(localeFile, namespace, key, apply);
      if (deleted) {
        console.log(`    ✅ ${lang}/${namespace}.ts${apply ? '' : '（演练）'}`);
        deletedCount++;
      }
    }

    if (deletedCount === LANGUAGES.length) {
      console.log(`  ✅ 完成: 已从全部 ${LANGUAGES.length} 个语种删除${apply ? '' : '（演练）'}`);
      successCount++;
    } else if (deletedCount === 0) {
      console.log(`  ⚠️  未找到: 该键可能已被删除`);
    } else {
      console.log(`  ⚠️  部分删除 (${deletedCount}/${LANGUAGES.length})`);
      skipCount++;
    }
  }

  console.log('\n' + '='.repeat(60));
  console.log(`📊 清理结果统计`);
  console.log('='.repeat(60));
  console.log(`✅ 成功删除: ${successCount} 个`);
  console.log(`⚠️  跳过/部分: ${skipCount} 个`);
  console.log(`📌 总计处理: ${deadKeys.length} 个`);

  if (!apply) {
    console.log(`\n🧪 演练结束（未写盘）。确认无误后加 --apply 重跑。`);
    console.log(`🧪 复核门：pnpm run i18n:shared-dead:check  /  pnpm run i18n:key-parity:check  /  pnpm run i18n:check:strict`);
    return;
  }

  if (successCount === deadKeys.length) {
    console.log(`\n✅ 全部清理成功！`);
    console.log(`\n🧪 复核门：pnpm run i18n:shared-dead:check  /  pnpm run i18n:key-parity:check  /  pnpm run i18n:check:strict`);
  } else {
    console.log(`\n⚠️  请手工检查并重试`);
    process.exit(1);
  }
}

// ── 导出（供门测试直接调用纯函数；直接执行时才跑 main）────────────────────
export {
  parseLocaleKeyPaths,
  deleteKeyPathFromContent,
  deleteKeyFromLocale,
  verifyKeyNotInUse,
  syntaxCheck,
  braceDelta,
  listLocaleDirs,
};

const invokedDirectly =
  process.argv[1] && import.meta.url === pathToFileURL(path.resolve(process.argv[1])).href;
if (invokedDirectly) {
  main().catch((err) => {
    console.error('❌ 执行出错:', err);
    process.exit(1);
  });
}
