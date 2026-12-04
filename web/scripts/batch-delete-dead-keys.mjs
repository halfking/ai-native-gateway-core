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
 * ── 2026-12-05（12h 修订审计轮 · P0-2）三处修正 ──────────────────────────────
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
 */

import fs from 'fs';
import path from 'path';
import { fileURLToPath } from 'url';
import { execFileSync } from 'node:child_process';

const __dirname = path.dirname(fileURLToPath(import.meta.url));
// ★ 2026-12-05（12h 修订审计轮 · P0-2）④ 路径修正：
//   本脚本住在 web/scripts/ ⇒ src 在【../src】、不是 ../../src
//   ⇒ 旧形态的 '../../src/locales' 解析到 <repo>/src/locales（不存在）
//   ⇒ 工具从落地起就没找到过任何 locale 目录 ⇒ 一次也没真正删过键。
const LOCALES_PATH = path.join(__dirname, '../src/locales');
const SRC_PATH = path.join(__dirname, '../src');

/** 真实语种目录（从磁盘枚举，不硬编码 ⇒ 不会再与真实布局漂移）。 */
function listLocaleDirs() {
  if (!fs.existsSync(LOCALES_PATH)) {
    console.error(`❌ 找不到 locale 目录: ${LOCALES_PATH}`);
    process.exit(1);
  }
  return fs
    .readdirSync(LOCALES_PATH, { withFileTypes: true })
    .filter((e) => e.isDirectory())
    .map((e) => e.name)
    .sort();
}

const LANGUAGES = listLocaleDirs();
// 键集分裂的守门：少于 8 个语种 ⇒ 不许跑（否则又是"只删了一部分"）。
if (LANGUAGES.length < 8) {
  console.error(
    `❌ 只枚举到 ${LANGUAGES.length} 个 locale 目录（${LANGUAGES.join(', ')}）` +
      ` ⇒ 预期 8 个 ⇒ 拒绝执行（避免再次只改一部分语种）`
  );
  process.exit(1);
}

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

/**
 * 从单个locale文件中删除键
 */
function deleteKeyFromLocale(filePath, namespace, key, apply) {
  if (!fs.existsSync(filePath)) {
    console.warn(`⚠️  文件不存在: ${filePath}`);
    return false;
  }

  try {
    const content = fs.readFileSync(filePath, 'utf-8');

    // 加载TypeScript/JavaScript对象
    // 假设格式为: export default { key1: "value1", key2: "value2" }
    const match = content.match(/export\s+default\s+(\{[\s\S]*\})/);
    if (!match) {
      console.warn(`⚠️  无法解析文件结构: ${filePath}`);
      return false;
    }

    const objStr = match[1];
    const esc = key.replace(/[.*+?^${}()|[\]\\]/g, '\\$&');
    // 匹配模式: "key": "value" 或 key: "value" (带或不带引号)
    const patterns = [
      new RegExp(`\\s*["']?${esc}["']?\\s*:\\s*["'].*?["'],?\\s*\\n`, 'g'),
      new RegExp(`\\s*["']?${esc}["']?\\s*:\\s*["'].*?["'],?\\s*$`, 'm'),
    ];

    let modified = objStr;
    for (const pattern of patterns) {
      if (pattern.test(modified)) {
        modified = modified.replace(pattern, '\n');
        break;
      }
    }

    // 重建文件内容
    const header = content.substring(0, match.index);
    const footer = content.substring(match.index + match[0].length);
    const newContent = header + 'export default ' + modified + footer;

    // 检查是否有实际改动
    if (newContent === content) {
      return false; // 未找到该键
    }

    if (apply) {
      fs.writeFileSync(filePath, newContent, 'utf-8');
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
    console.log(`🧪 验证棘轮门: pnpm run test:i18n-dead-key-ratchet`);
    return;
  }

  if (successCount === deadKeys.length) {
    console.log(`\n✅ 全部清理成功！`);
    console.log(`\n🧪 验证棘轮门: pnpm run test:i18n-dead-key-ratchet`);
  } else {
    console.log(`\n⚠️  请手工检查并重试`);
    process.exit(1);
  }
}

main().catch((err) => {
  console.error('❌ 执行出错:', err);
  process.exit(1);
});
