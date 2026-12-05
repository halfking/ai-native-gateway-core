#!/usr/bin/env node
/**
 * 使用AST解析来删除嵌套的死键
 * 这个脚本使用正则表达式和上下文感知的删除策略
 */

import fs from 'fs';
import path from 'path';
import { fileURLToPath } from 'url';

const __dirname = path.dirname(fileURLToPath(import.meta.url));

// 要删除的26个死键及其对应的文件和容器
const deadKeysMap = {
  'common': {
    'piAnalysis.page': ['statFalsePositiveRate'],
    'terms': ['triggeredAt']
  },
  'dashboard': {
    'operational': ['degradedReason', 'lastStatus', 'probeLoop', 'systemHealthSelfcheck', 'timeRange30d']
  },
  'routingOverride': {
    'filter': ['newOverride']
  },
  'sessionAnalytics': {
    'metric': ['activeUsers', 'avgTokens', 'successRate'],
    'section': ['topUsers']
  },
  'sessions': {
    'stats': ['last7Days', 'periodNew'],
    'userProfile.helpContent': ['internalCostDesc'],
    'userProfile.listHelp': ['identityDesc', 'windowDesc']
  },
  'simpleMode': {
    'providers': ['enable', 'modelsEmpty', 'modelsWithRequests']
  },
  'standardModelPricing': {
    'market': ['colMarketMin', 'colPlatforms', 'colVendor', 'empty', 'searchPlaceholder', 'syncAsOf']
  }
};

const locales = ['zh-CN', 'en-US', 'ja-JP', 'fr-FR', 'de-DE', 'es-ES', 'zh-TW'];
const baseDir = path.join(__dirname, '../src/locales');

/**
 * 删除对象字面量中的键值对
 * 策略: 找到键，删除整个键:值,表达式
 */
function deleteKeyFromObject(content, keyToDelete) {
  // 策略1: 匹配 `,\s+keyName:\s+value,` 的模式
  const pattern1 = new RegExp(`,\\s+${keyToDelete}:\\s+(?:'[^']*'|"[^"]*"|\\{[^}]*\\}),`, 'g');
  if (pattern1.test(content)) {
    return content.replace(pattern1, ',');
  }
  
  // 策略2: 匹配 `keyName:\s+value,` 在行首的模式
  const pattern2 = new RegExp(`^\\s+${keyToDelete}:\\s+(?:'[^']*'|"[^"]*"|\\{[^}]*\\}),?\\s*$`, 'gm');
  if (pattern2.test(content)) {
    return content.replace(pattern2, '');
  }
  
  // 策略3: 匹配同行内的 `keyName: value,` 
  const pattern3 = new RegExp(`${keyToDelete}:\\s+(?:'[^']*'|"[^"]*"),\\s*`, 'g');
  if (pattern3.test(content)) {
    // 只替换一次，避免重复删除
    let count = 0;
    return content.replace(pattern3, () => {
      count++;
      return count === 1 ? '' : arguments[0];
    });
  }
  
  return content;
}

/**
 * 清理多余的逗号和空格
 */
function cleanupFormatting(content) {
  // 修复: 'value'  keyName: (缺失逗号)
  content = content.replace(/(['"])\s+([a-zA-Z_][\w.]*)\s*:/g, '$1,\n    $2:');
  
  // 修复: ,, (重复逗号)
  content = content.replace(/,\s*,/g, ',');
  
  // 修复: { , (开括号后的逗号)
  content = content.replace(/\{\s*,/g, '{');
  
  // 修复: , } (结括号前的逗号)
  content = content.replace(/,\s*\}/g, '\n  }');
  
  return content;
}

let totalDeleted = 0;
let filesModified = 0;

for (const locale of locales) {
  const localeDir = path.join(baseDir, locale);
  if (!fs.existsSync(localeDir)) continue;
  
  for (const [namespace, containerMap] of Object.entries(deadKeysMap)) {
    const filePath = path.join(localeDir, `${namespace}.ts`);
    if (!fs.existsSync(filePath)) continue;
    
    let content = fs.readFileSync(filePath, 'utf-8');
    let modified = false;
    
    for (const [container, keys] of Object.entries(containerMap)) {
      for (const key of keys) {
        const beforeLength = content.length;
        content = deleteKeyFromObject(content, key);
 
        if (content.length < beforeLength) {
   totalDeleted++;
   modified = true;
   console.log(`✓ ${locale}/${namespace}.ts: 删除 ${container}.${key}`);
        }
      }
    }
    
    if (modified) {
      // 清理格式
      content = cleanupFormatting(content);
      
      fs.writeFileSync(filePath, content, 'utf-8');
      filesModified++;
    }
  }
}

console.log(`\n========== 删除完成 ==========`);
console.log(`修改文件数: ${filesModified}`);
console.log(`删除键数: ${totalDeleted}/${Object.values(deadKeysMap).reduce((sum, cm) => sum + Object.values(cm).reduce((s, keys) => s + keys.length, 0), 0) * locales.length}`);
