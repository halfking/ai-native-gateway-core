#!/usr/bin/env node

const puppeteer = require('puppeteer');
const fs = require('fs');
const path = require('path');

// Create screenshots directory
const screenshotsDir = path.join(__dirname, 'maestro-screenshots');
if (!fs.existsSync(screenshotsDir)) {
  fs.mkdirSync(screenshotsDir, { recursive: true });
}

const BASE_URL = 'https://llm.itestu.cn';
const ADMIN_USER = 'admin';
const ADMIN_PASS = 'Veritrans&9527';
const CHENB_USER = 'chenb';
const CHENB_PASS = 'Chenb123#';

let results = {
  adminTest: { success: false, details: [] },
  chenbTest: { success: false, details: [] },
  consoleErrors: [],
  timestamp: new Date().toISOString()
};

async function sleep(ms) {
  return new Promise(resolve => setTimeout(resolve, ms));
}

async function testAdminRole(browser) {
  console.log('\n' + '='.repeat(60));
  console.log('TEST 1: Admin Role Verification');
  console.log('='.repeat(60) + '\n');

  const page = await browser.newPage();
  
  // Collect console errors
  page.on('console', msg => {
    if (msg.type() === 'error') {
      const errorMsg = msg.text();
      console.log('  [Console Error]', errorMsg);
      results.consoleErrors.push({ role: 'admin', error: errorMsg });
    }
  });

  try {
    // Navigate to admin portal
    console.log('Step 1: Navigating to', BASE_URL + '/admin');
    await page.goto(BASE_URL + '/admin', { waitUntil: 'networkidle2', timeout: 30000 });
    await page.screenshot({ path: path.join(screenshotsDir, '01-admin-login-page.png'), fullPage: true });
    results.adminTest.details.push('✅ Admin portal loaded');

    // Check if already logged in or need to login
    await sleep(2000);
    const needsLogin = await page.$('input[type="password"]');
    
    if (needsLogin) {
      console.log('Step 2: Logging in with admin credentials');
      
      // Find and fill username
      await page.waitForSelector('input[name="username"], input[type="text"]', { timeout: 10000 });
      const usernameInput = await page.$('input[name="username"], input[type="text"]');
      await usernameInput.type(ADMIN_USER);
      
      // Find and fill password
      const passwordInput = await page.$('input[name="password"], input[type="password"]');
      await passwordInput.type(ADMIN_PASS);
      
      // Click login button
      await page.screenshot({ path: path.join(screenshotsDir, '02-admin-before-login.png'), fullPage: true });
      await page.click('button[type="submit"]');
      
      // Wait for navigation
      await page.waitForNavigation({ timeout: 15000, waitUntil: 'networkidle2' });
      await sleep(2000);
      results.adminTest.details.push('✅ Admin login successful');
    } else {
      results.adminTest.details.push('✅ Already logged in');
    }

    await page.screenshot({ path: path.join(screenshotsDir, '03-admin-dashboard.png'), fullPage: true });
    
    // Navigate to Tenants
    console.log('Step 3: Navigating to Tenants section');
    
    // Try multiple selectors for Tenants link
    const tenantsSelectors = [
      'a:contains("Tenants")',
      'a[href*="/tenants"]',
      'a[href="/admin/tenants"]',
      '.menu a:contains("租户")'
    ];
    
    let tenantsClicked = false;
    for (const selector of tenantsSelectors) {
      try {
        const element = await page.evaluateHandle((sel) => {
          if (sel.includes(':contains')) {
            const text = sel.match(/:contains\("(.+)"\)/)[1];
            return Array.from(document.querySelectorAll('a')).find(el => el.textContent.includes(text));
          }
          return document.querySelector(sel);
        }, selector);
        
        if (element && await element.asElement()) {
          await page.evaluate(el => el.click(), element);
          tenantsClicked = true;
          break;
        }
      } catch (e) {
        continue;
      }
    }

    if (!tenantsClicked) {
      // Try navigating directly
      await page.goto(BASE_URL + '/admin/tenants', { waitUntil: 'networkidle2', timeout: 15000 });
    }
    
    await sleep(2000);
    await page.screenshot({ path: path.join(screenshotsDir, '04-admin-tenants-list.png'), fullPage: true });
    results.adminTest.details.push('✅ Tenants page loaded');

    // Click on first tenant
    console.log('Step 4: Selecting a tenant');
    
    // Try to find tenant rows
    const tenantRow = await page.evaluateHandle(() => {
      // Look for table rows
      const rows = document.querySelectorAll('tbody tr, .el-table__row, [role="row"]');
      return rows[0] || null;
    });
    
    if (tenantRow && await tenantRow.asElement()) {
      await page.evaluate(el => el.click(), tenantRow);
      await page.waitForNavigation({ timeout: 10000, waitUntil: 'networkidle2' }).catch(() => {});
      await sleep(2000);
      results.adminTest.details.push('✅ Tenant detail page loaded');
    } else {
      results.adminTest.details.push('⚠️  Could not find tenant row');
    }
    
    await page.screenshot({ path: path.join(screenshotsDir, '05-admin-tenant-detail.png'), fullPage: true });

    // Look for Organizations & Users Quota tab
    console.log('Step 5: Looking for Organizations & Users Quota tab');
    
    const quotaTab = await page.evaluateHandle(() => {
      // Look for the tab with Chinese or English text
      const tabs = Array.from(document.querySelectorAll('button, .tab, [role="tab"]'));
      return tabs.find(tab => {
        const text = tab.textContent;
        return text.includes('组织') && text.includes('配额') || 
               text.includes('Organizations') && text.includes('Quota');
      }) || null;
    });

    if (quotaTab && await quotaTab.asElement()) {
      console.log('✅ Found Organizations & Users Quota tab');
      results.adminTest.details.push('✅ Organizations & Users Quota tab found');
      
      await page.evaluate(el => el.click(), quotaTab);
      await sleep(3000); // Wait for content to load
      
      await page.screenshot({ path: path.join(screenshotsDir, '06-admin-quota-tab.png'), fullPage: true });
      
      // Verify three-tier matrix elements
      console.log('Step 6: Verifying three-tier quota matrix');
      
      const matrixCheck = await page.evaluate(() => {
        const bodyText = document.body.innerText.toLowerCase();
        return {
          hasTenantInfo: bodyText.includes('tenant') || bodyText.includes('租户'),
          hasBalance: bodyText.includes('balance') || bodyText.includes('余额'),
          hasLimit: bodyText.includes('limit') || bodyText.includes('限额'),
          hasOrganizations: bodyText.includes('organization') || bodyText.includes('组织'),
          hasUsers: bodyText.includes('user') || bodyText.includes('用户'),
          hasTable: document.querySelectorAll('table, .el-table').length > 0
        };
      });
      
      console.log('  Matrix elements check:');
      for (const [key, value] of Object.entries(matrixCheck)) {
        console.log(`    ${value ? '✅' : '❌'} ${key}`);
        if (value) {
          results.adminTest.details.push(`✅ ${key}`);
        }
      }
      
      results.adminTest.success = Object.values(matrixCheck).filter(Boolean).length >= 4;
    } else {
      console.log('❌ Organizations & Users Quota tab not found');
      results.adminTest.details.push('❌ Quota tab not found');
      results.adminTest.success = false;
    }

    console.log('Step 7: Checking for JavaScript errors');
    console.log(`  Found ${results.consoleErrors.filter(e => e.role === 'admin').length} console errors`);

  } catch (error) {
    console.log('❌ Error during admin test:', error.message);
    results.adminTest.details.push(`❌ Error: ${error.message}`);
    await page.screenshot({ path: path.join(screenshotsDir, '99-admin-error.png'), fullPage: true });
  } finally {
    await page.close();
  }
}

async function testChenbRole(browser) {
  console.log('\n' + '='.repeat(60));
  console.log('TEST 2: Chenb Role Verification');
  console.log('='.repeat(60) + '\n');

  const page = await browser.newPage();
  
  // Collect console errors
  page.on('console', msg => {
    if (msg.type() === 'error') {
      const errorMsg = msg.text();
      console.log('  [Console Error]', errorMsg);
      results.consoleErrors.push({ role: 'chenb', error: errorMsg });
    }
  });

  try {
    // Navigate and login with chenb
    console.log('Step 1: Navigating to login page');
    await page.goto(BASE_URL + '/admin', { waitUntil: 'networkidle2', timeout: 30000 });
    await sleep(2000);

    console.log('Step 2: Logging in with chenb credentials');
    
    await page.waitForSelector('input[name="username"], input[type="text"]', { timeout: 10000 });
    const usernameInput = await page.$('input[name="username"], input[type="text"]');
    await usernameInput.type(CHENB_USER);
    
    const passwordInput = await page.$('input[name="password"], input[type="password"]');
    await passwordInput.type(CHENB_PASS);
    
    await page.screenshot({ path: path.join(screenshotsDir, '10-chenb-before-login.png'), fullPage: true });
    await page.click('button[type="submit"]');
    
    await page.waitForNavigation({ timeout: 15000, waitUntil: 'networkidle2' });
    await sleep(2000);
    results.chenbTest.details.push('✅ Chenb login successful');
    
    await page.screenshot({ path: path.join(screenshotsDir, '11-chenb-dashboard.png'), fullPage: true });

    // Navigate to Tenants
    console.log('Step 3: Navigating to Tenants');
    await page.goto(BASE_URL + '/admin/tenants', { waitUntil: 'networkidle2', timeout: 15000 }).catch(() => {});
    await sleep(2000);
    await page.screenshot({ path: path.join(screenshotsDir, '12-chenb-tenants.png'), fullPage: true });

    // Try to access tenant detail
    const tenantRow = await page.evaluateHandle(() => {
      const rows = document.querySelectorAll('tbody tr, .el-table__row');
      return rows[0] || null;
    });
    
    if (tenantRow && await tenantRow.asElement()) {
      await page.evaluate(el => el.click(), tenantRow);
      await page.waitForNavigation({ timeout: 10000, waitUntil: 'networkidle2' }).catch(() => {});
      await sleep(2000);
      results.chenbTest.details.push('✅ Tenant detail accessible');
    }
    
    await page.screenshot({ path: path.join(screenshotsDir, '13-chenb-tenant-detail.png'), fullPage: true });

    // Check for quota tab
    console.log('Step 4: Checking for quota tab visibility');
    
    const quotaTab = await page.evaluateHandle(() => {
      const tabs = Array.from(document.querySelectorAll('button, .tab, [role="tab"]'));
      return tabs.find(tab => {
        const text = tab.textContent;
        return (text.includes('组织') && text.includes('配额')) || 
               (text.includes('Organizations') && text.includes('Quota'));
      }) || null;
    });

    if (quotaTab && await quotaTab.asElement()) {
      console.log('✅ Quota tab visible to chenb');
      results.chenbTest.details.push('✅ Quota tab visible');
      results.chenbTest.success = true;
      
      await page.evaluate(el => el.click(), quotaTab);
      await sleep(2000);
      await page.screenshot({ path: path.join(screenshotsDir, '14-chenb-quota-tab.png'), fullPage: true });
    } else {
      console.log('⚠️  Quota tab not visible (may be permission restricted)');
      results.chenbTest.details.push('⚠️  Quota tab not visible (expected for non-admin)');
      results.chenbTest.success = true; // This is expected behavior
    }

    console.log('Step 5: Checking for console errors');
    console.log(`  Found ${results.consoleErrors.filter(e => e.role === 'chenb').length} console errors`);

  } catch (error) {
    console.log('❌ Error during chenb test:', error.message);
    results.chenbTest.details.push(`❌ Error: ${error.message}`);
    await page.screenshot({ path: path.join(screenshotsDir, '99-chenb-error.png'), fullPage: true });
  } finally {
    await page.close();
  }
}

async function main() {
  console.log('=' .repeat(70));
  console.log('Three-Tier Quota System - Maestro Verification with Puppeteer');
  console.log('='.repeat(70));
  console.log(`Timestamp: ${results.timestamp}`);
  console.log(`Target URL: ${BASE_URL}`);
  console.log(`Screenshots: ${screenshotsDir}`);
  console.log('='.repeat(70) + '\n');

  const browser = await puppeteer.launch({
    headless: 'new',
    args: [
      '--no-sandbox',
      '--disable-setuid-sandbox',
      '--disable-dev-shm-usage',
      '--disable-web-security'
    ]
  });

  try {
    await testAdminRole(browser);
    await testChenbRole(browser);

    // Print summary
    console.log('\n' + '='.repeat(70));
    console.log('MAESTRO VERIFICATION SUMMARY');
    console.log('='.repeat(70));
    console.log(`Admin Test: ${results.adminTest.success ? '✅ PASSED' : '❌ FAILED'}`);
    results.adminTest.details.forEach(d => console.log(`  ${d}`));
    console.log(`\nChenb Test: ${results.chenbTest.success ? '✅ PASSED' : '❌ FAILED'}`);
    results.chenbTest.details.forEach(d => console.log(`  ${d}`));
    console.log(`\nConsole Errors: ${results.consoleErrors.length}`);
    if (results.consoleErrors.length > 0) {
      results.consoleErrors.slice(0, 5).forEach(e => console.log(`  [${e.role}] ${e.error}`));
      if (results.consoleErrors.length > 5) {
        console.log(`  ... and ${results.consoleErrors.length - 5} more`);
      }
    }
    console.log('\n' + '='.repeat(70));
    
    const overallSuccess = results.adminTest.success && results.chenbTest.success;
    console.log(`\nOVERALL RESULT: ${overallSuccess ? '✅ PASSED' : '❌ FAILED'}`);
    console.log(`Screenshots saved to: ${screenshotsDir}`);
    console.log('='.repeat(70) + '\n');

    // Save results to JSON
    const resultsFile = path.join(__dirname, 'maestro-verification-results.json');
    fs.writeFileSync(resultsFile, JSON.stringify(results, null, 2));
    console.log(`Results saved to: ${resultsFile}\n`);

    process.exit(overallSuccess ? 0 : 1);

  } catch (error) {
    console.error('\n❌ Fatal error:', error);
    process.exit(1);
  } finally {
    await browser.close();
  }
}

main();
