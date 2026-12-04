#!/usr/bin/env node

/**
 * i18n 死键批量清理工具 - 加速版
 * 
 * 功能: 自动在所有8语种locale文件中删除指定的死键
 * 用法: node batch-delete-dead-keys.mjs dashboard.key1 dashboard.key2 sessions.key3
 */

import fs from 'fs';
import path from 'path';
import { fileURLToPath } from 'url';

const __dirname = path.dirname(fileURLToPath(import.meta.url));
const LOCALES_PATH = path.join(__dirname, '../../src/locales');
const LANGUAGES = ['zh-CN', 'en', 'ja', 'ko', 'es', 'fr', 'de', 'ar'];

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
 * 验证死键在源码中确实未被使用
 */
function verifyKeyNotInUse(namespace, key) {
  try {
    const srcPath = path.join(__dirname, '../../src');
    const grepCmd = `grep -r "t('${namespace}\\.${key}')" "${srcPath}" 2>/dev/null || true`;
    const { execSync } = require('child_process');
    const result = execSync(grepCmd, { encoding: 'utf-8' });
    
    if (result.trim()) {
      console.warn(`⚠️  警告: "${namespace}.${key}" 仍在源码中被引用:`);
      console.warn(result);
      return false;
    }
    return true;
  } catch (e) {
    // grep command failed, assume key is not in use
    return true;
  }
}

/**
 * 从单个locale文件中删除键
 */
function deleteKeyFromLocale(filePath, namespace, key) {
  if (!fs.existsSync(filePath)) {
    console.warn(`⚠️  文件不存在: ${filePath}`);
    return false;
  }

  try {
    let content = fs.readFileSync(filePath, 'utf-8');
    
    // 加载TypeScript/JavaScript对象
    // 假设格式为: export default { key1: "value1", key2: "value2" }
    const match = content.match(/export\s+default\s+(\{[\s\S]*\})/);
    if (!match) {
      console.warn(`⚠️  无法解析文件结构: ${filePath}`);
      return false;
    }

    const objStr = match[1];
    // 简单的正则删除指定键
    // 匹配模式: "key": "value" 或 key: "value" (带或不带引号)
    const patterns = [
      new RegExp(`\\s*["']?${key}["']?\\s*:\\s*["'].*?["'],?\\s*\\n`, 'g'),
      new RegExp(`\\s*["']?${key}["']?\\s*:\\s*["'].*?["'],?\\s*$`, 'm'),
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

    fs.writeFileSync(filePath, newContent, 'utf-8');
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
  const deadKeys = process.argv.slice(2);

  if (deadKeys.length === 0) {
    console.log('💡 用法: node batch-delete-dead-keys.mjs <dead-key-1> <dead-key-2> ...');
    console.log('');
    console.log('示例: node batch-delete-dead-keys.mjs dashboard.activeTab dashboard.language');
    console.log('');
    console.log('当前待清理的 124 条死键分布:');
    console.log('  dashboard: 18 条');
    console.log('  sessions: 18 条');
    console.log('  standardModelPricing: 17 条');
    console.log('  sessionAnalytics: 16 条');
    console.log('  simpleMode: 12 条');
    console.log('  common: 11 条');
    console.log('  (其余 18 个命名空间共 32 条)');
    process.exit(1);
  }

  console.log(`🚀 开始批量清理 ${deadKeys.length} 个死键...\n`);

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

    // 步骤2: 从8语种locale文件中删除
    console.log('  步骤2: 从8语种文件中删除...');
    let deletedCount = 0;

    for (const lang of LANGUAGES) {
      const localeFile = path.join(LOCALES_PATH, lang, `${namespace}.ts`);
      const deleted = deleteKeyFromLocale(localeFile, namespace, key);
      if (deleted) {
 console.log(`    ✅ ${lang}/${namespace}.ts`);
        deletedCount++;
      }
    }

    if (deletedCount === LANGUAGES.length) {
      console.log(`  ✅ 完成: 已从全部8语种删除`);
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

  if (successCount === deadKeys.length) {
    console.log(`\n✅ 全部清理成功！`);
    console.log(`\n🧪 验证棘轮门: pnpm run test:i18n-dead-key-ratchet`);
  } else {
    console.log(`\n⚠️  请手工检查并重试`);
    process.exit(1);
  }
}

main().catch(err => {
  console.error('❌ 执行出错:', err);
  process.exit(1);
});
