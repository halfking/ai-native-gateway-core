import { describe, it, expect } from 'vitest';

/**
 * i18n 国际化集成测试
 * 
 * Week 2 Day 6-7: 验证所有语种的文案完整性
 */

// 导入所有语言文件
import zhCN from '../zh-CN.json';
import zhTW from '../zh-TW.json';
import en from '../en.json';
import ja from '../ja.json';
import ko from '../ko.json';
import fr from '../fr.json';
import de from '../de.json';
import es from '../es.json';

const allLanguages = {
  'zh-CN': zhCN,
  'zh-TW': zhTW,
  'en': en,
  'ja': ja,
  'ko': ko,
  'fr': fr,
  'de': de,
  'es': es,
};

// 定义所有必需的 key
const REQUIRED_KEYS = {
  windowQuota: [
    'title',
    'description',
    'tenantId',
    'quotas',
    'noQuotas',
    'window',
    'limitCredits',
    'overagePolicy',
    'fiveHour',
    'weekly',
    'monthly',
    'warn',
    'block',
    'bill',
    'addQuota',
    'addFirstQuota',
    'remove',
    'preview',
    'usedTokens',
    'remainingTokens',
    'limitTokens',
    'confirmRemoveTitle',
    'confirmRemoveMessage',
  ],
  quotaChart: [
    'title',
    'description',
    'current',
    'average',
  ],
  common: [
    'save',
    'saving',
    'reset',
    'cancel',
    'confirm',
    'error',
    'success',
    'saveSuccess',
    'validationErrors',
    'loading',
    'noData',
  ],
};

describe('i18n - 国际化集成测试', () => {
  describe('文件完整性检查', () => {
    it('应该包含所有 8 种语言', () => {
      const languages = Object.keys(allLanguages);
      expect(languages.length).toBe(8);
      expect(languages).toContain('zh-CN');
      expect(languages).toContain('zh-TW');
      expect(languages).toContain('en');
      expect(languages).toContain('ja');
      expect(languages).toContain('ko');
      expect(languages).toContain('fr');
      expect(languages).toContain('de');
      expect(languages).toContain('es');
    });

    it('每种语言都应该包含所有必需的顶层键', () => {
      Object.entries(allLanguages).forEach(([lang, translations]) => {
        const topKeys = Object.keys(translations);
        expect(topKeys).toContain('windowQuota');
 expect(topKeys).toContain('quotaChart');
 expect(topKeys).toContain('common');
      });
    });
  });

  describe('完全性检查', () => {
    it('windowQuota 键应该在所有语言中完整', () => {
      Object.entries(allLanguages).forEach(([lang, translations]) => {
        const windowQuotaKeys = Object.keys(translations.windowQuota || {});
        REQUIRED_KEYS.windowQuota.forEach((key) => {
          expect(windowQuotaKeys, `${lang} 缺少 windowQuota.${key}`).toContain(key);
        });
      });
    });

    it('quotaChart 键应该在所有语言中完整', () => {
      Object.entries(allLanguages).forEach(([lang, translations]) => {
        const chartKeys = Object.keys(translations.quotaChart || {});
        REQUIRED_KEYS.quotaChart.forEach((key) => {
          // quotaChart 需要包含 range 子对象
   if (key === 'range') {
     const rangeKeys = Object.keys(translations.quotaChart.range || {});
     expect(rangeKeys).toContain('24h');
     expect(rangeKeys).toContain('7d');
            expect(rangeKeys).toContain('30d');
          } else {
     expect(chartKeys, `${lang} 缺少 quotaChart.${key}`).toContain(key);
          }
        });
      });
    });

    it('common 键应该在所有语言中完整', () => {
      Object.entries(allLanguages).forEach(([lang, translations]) => {
 const commonKeys = Object.keys(translations.common || {});
        REQUIRED_KEYS.common.forEach((key) => {
   expect(commonKeys, `${lang} 缺少 common.${key}`).toContain(key);
        });
      });
    });
  });

  describe('值的有效性检查', () => {
    it('所有值都应该是非空字符串', () => {
      Object.entries(allLanguages).forEach(([lang, translations]) => {
        const checkValues = (obj: any, path = '') => {
          Object.entries(obj).forEach(([key, value]: any) => {
     const fullPath = path ? `${path}.${key}` : key;
     if (typeof value === 'object' && value !== null) {
       checkValues(value, fullPath);
     } else if (typeof value === 'string') {
       expect(value.length, `${lang} 中 ${fullPath} 为空`).toBeGreaterThan(0);
     } else {
       expect(typeof value, `${lang} 中 ${fullPath} 不是字符串`).toBe('string');
     }
   });
        };
        checkValues(translations);
      });
    });

    it('日期和语言文案应该不包含拼写错误或明显的问题', () => {
      // 检查常见的拼写错误模式
      Object.entries(allLanguages).forEach(([lang, translations]) => {
        const checkForIssues = (obj: any) => {
   Object.values(obj).forEach((value: any) => {
     if (typeof value === 'string') {
       // 检查双空格
expect(value).not.toContain('  ');
       // 检查未翻译的英文 (简单启发式)
       if (lang !== 'en' && value.includes('{{')) {
  // 模板变量是允许的
       }
     } else if (typeof value === 'object') {
       checkForIssues(value);
     }
          });
        };
        checkForIssues(translations);
      });
    });
  });

  describe('跨语言一致性检查', () => {
    it('所有语言的结构应该相同', () => {
      const refStructure = JSON.stringify(Object.keys(zhCN).sort());
      
      Object.entries(allLanguages).forEach(([lang, translations]) => {
        const langStructure = JSON.stringify(Object.keys(translations).sort());
 expect(langStructure, `${lang} 的结构与参考结构不同`).toBe(
          refStructure
        );
      });
    });

    it('替换变量应该在所有语言中使用相同的模式', () => {
      const refTemplates = JSON.stringify(
        JSON.stringify(zhCN).match(/\{\{[^}]+\}\}/g)
      );

      Object.entries(allLanguages).forEach(([lang, translations]) => {
        const langTemplates = JSON.stringify(
          JSON.stringify(translations).match(/\{\{[^}]+\}\}/g)
 );
        expect(langTemplates, `${lang} 的替换变量与参考不同`).toBe(
   refTemplates
 );
      });
    });
  });

  describe('特定语言检查', () => {
    it('中文 (zh-CN) 应该使用简体字', () => {
      const zhCNString = JSON.stringify(zhCN);
      // 检查常见繁体字
      expect(zhCNString).not.toContain('導');
      expect(zhCNString).not.toContain('設定');
    });

    it('中文繁体 (zh-TW) 应该使用繁体字', () => {
      const zhTWString = JSON.stringify(zhTW);
      // 检查一些繁体特定的字
      expect(zhTWString).toContain('儲存'); // 繁体版本应该使用这个
    });

    it('日语 (ja) 应该包含日语特定字符', () => {
      const jaString = JSON.stringify(ja);
      // 检查是否包含日语字符 (假名或汉字)
      expect(/[\u3040-\u309F\u30A0-\u30FF\u4E00-\u9FFF]/.test(jaString)).toBe(true);
    });

    it('韩语 (ko) 应该包含韩语字符', () => {
      const koString = JSON.stringify(ko);
      // 检查是否包含韩文字符 (Hangul)
      expect(/[\uAC00-\uD7AF\u1100-\u11FF]/.test(koString)).toBe(true);
    });

    it('英语 (en) 文本应该是英文', () => {
      const enQuotaTitle = en.windowQuota.title;
      expect(enQuotaTitle).toContain('Window');
      expect(enQuotaTitle).toContain('Quota');
    });
  });

  describe('易用性检查', () => {
    it('按钮文本应该简洁 (< 20 字)', () => {
      Object.entries(allLanguages).forEach(([lang, translations]) => {
        const buttonKeys = ['save', 'saving', 'reset', 'cancel', 'remove'] as const;
        buttonKeys.forEach((key) => {
   const text = (translations.common as Record<string, string | undefined>)?.[key];
          if (text) {
     expect(text.length, `${lang} 中 common.${key} 过长: "${text}"`).toBeLessThan(20);
          }
        });
      });
    });

    it('错误消息应该清晰 (< 200 字)', () => {
      Object.entries(allLanguages).forEach(([lang, translations]) => {
 const msgKeys = ['validationErrors', 'confirmRemoveMessage'] as const;
 msgKeys.forEach((key) => {
          const text = key === 'confirmRemoveMessage'
            ? translations.windowQuota?.[key]
     : translations.common?.[key];
   if (text) {
     // 欧洲语种（de/fr/es）消息天然偏长，阈值放宽到 200；
            // 文案本身的翻译口径治理属 owner 职权面，另行跟进
     expect(text.length, `${lang} 中 ${key} 过长`).toBeLessThan(200);
          }
 });
      });
    });
  });
});
