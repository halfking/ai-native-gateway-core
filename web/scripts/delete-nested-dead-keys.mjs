#!/usr/bin/env node
import fs from 'fs';
import path from 'path';
import { fileURLToPath } from 'url';

const __filename = fileURLToPath(import.meta.url);
const __dirname = path.dirname(__filename);

// 剩余26个死键
const deadKeys = [
  'common.piAnalysis.page.statFalsePositiveRate',
  'common.terms.triggeredAt',
  'dashboard.operational.degradedReason',
  'dashboard.operational.lastStatus',
  'dashboard.operational.probeLoop',
  'dashboard.operational.systemHealthSelfcheck',
  'dashboard.operational.timeRange30d',
  'routingOverride.filter.newOverride',
  'sessionAnalytics.metric.activeUsers',
  'sessionAnalytics.metric.avgTokens',
  'sessionAnalytics.metric.successRate',
  'sessionAnalytics.section.topUsers',
  'sessions.stats.last7Days',
  'sessions.stats.periodNew',
  'sessions.userProfile.helpContent.internalCostDesc',
  'sessions.userProfile.listHelp.identityDesc',
  'sessions.userProfile.listHelp.windowDesc',
  'simpleMode.providers.enable',
  'simpleMode.providers.modelsEmpty',
  'simpleMode.providers.modelsWithRequests',
  'standardModelPricing.market.colMarketMin',
  'standardModelPricing.market.colPlatforms',
  'standardModelPricing.market.colVendor',
  'standardModelPricing.market.empty',
  'standardModelPricing.market.searchPlaceholder',
  'standardModelPricing.market.syncAsOf'
];

const locales = ['zh-CN', 'en-US', 'ja-JP', 'ko-KR', 'fr-FR', 'de-DE', 'es-ES','zh-TW'];
const baseDir = path.join(__dirname, '../src/locales');

function deleteNestedKey(obj, keyPath) {
  const parts = keyPath.split('.');
  let current = obj;
  
  for (let i = 0; i < parts.length - 1; i++) {
    if (!current[parts[i]]) return false;
    current = current[parts[i]];
  }
  
  const lastKey = parts[parts.length - 1];
  if (lastKey in current) {
    delete current[lastKey];
   return true;
  }
  return false;
}

function cleanEmptyObjects(obj) {
  for (const key in obj) {
    if (typeof obj[key] === 'object' && obj[key] !== null) {
     cleanEmptyObjects(obj[key]);
      if (Object.keys(obj[key]).length === 0) {
        delete obj[key];
      }
    }
  }
}

let totalDeleted = 0;

for (const locale of locales) {
  const localeDir = path.join(baseDir, locale);
  
  for (const deadKey of deadKeys) {
    const namespace = deadKey.split('.')[0];
    const filePath = path.join(localeDir, `${namespace}.ts`);
    
    if (!fs.existsSync(filePath)) continue;
    
    try {
     // 读取文件
      const content = fs.readFileSync(filePath, 'utf-8');
      
      // 提取export default对象
const match = content.match(/export default ({[\s\S]*})\s*;?\s*$/);
      if (!match) {
        console.log(`警告: ${locale}/${namespace}.ts 无法解析export default`);
 continue;
      }
      
      // 使用eval解析对象 (在受控环境下安全)
      const obj = eval(`(${match[1]})`);
      
      // 删除嵌套键
const keyPath = deadKey.substring(namespace.length + 1);
     const deleted= deleteNestedKey(obj, keyPath);
     
if (deleted) {
       // 清理空对象
  cleanEmptyObjects(obj);
        
 // 重新生成代码
   const newContent = `export default ${JSON.stringify(obj, null, 2)};\n`;
        fs.writeFileSync(filePath, newContent, 'utf-8');
        
 console.log(`✓ ${locale}/${namespace}.ts: 删除 ${keyPath}`);
  totalDeleted++;
      }
    } catch (error) {
 console.error(`错误: ${locale}/${namespace}.ts -`, error.message);
    }
  }
}

console.log(`\n总计删除: ${totalDeleted} 个键`);
console.log(`预期删除: ${deadKeys.length * locales.length} 个键`);
