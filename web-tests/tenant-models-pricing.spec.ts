import { expect as playwrightExpect, test as base, type BrowserContext, type Locator, type Page } from '@playwright/test'

const expect = playwrightExpect.configure({ timeout: 15_000 })
const textModel = { code: 'e2e-gpt-text', name: 'Audit GPT Text' }
const visionModel = { code: 'e2e-audit-vision', name: 'Audit Vision' }
const inputCredits = '1250000'
const outputCredits = '2500000'

function requiredEnv(name: string): string {
  const value = process.env[name]
  if (!value) throw new Error(`Set ${name} to an isolated test account credential before running this suite`)
  return value
}

function isCatalogResponse(response: { url(): string; request(): { method(): string } }) {
  return new URL(response.url()).pathname === '/api/maas/models' && response.request().method() === 'GET'
}

function catalog(page: Page) {
  return page.locator('.tenant-models-page')
}

function tableRows(root: Locator) {
  return root.locator('table tbody tr')
}

function rowFor(root: Locator, model: typeof textModel) {
  return tableRows(root).filter({ hasText: model.code })
}

function cardFor(root: Locator, model: typeof textModel) {
  return root.getByTestId('card-list').getByRole('listitem').filter({ hasText: model.name })
}

async function expectPrice(cell: Locator, value: string) {
  await expect(cell).toHaveText(/^(?:\d+|\d{1,3}(?:[,\u00a0\u202f. ]\d{3})+)$/)
  expect((await cell.innerText()).replace(/[^0-9]/g, '')).toBe(value)
}

type TenantStorage = Awaited<ReturnType<BrowserContext['storageState']>>

const test = base.extend<{}, { tenantStorage: TenantStorage }>({
  tenantStorage: [async ({ browser }, use, workerInfo) => {
    const context = await browser.newContext({ baseURL: workerInfo.project.use.baseURL })
    context.setDefaultTimeout(45_000)
    let storage: TenantStorage
    try {
      const page = await context.newPage()
      await page.goto('/login', { waitUntil: 'domcontentloaded', timeout: 45_000 })
      const form = page.locator('form').filter({ has: page.locator('#login-password') })
      await form.locator('#login-username').fill(requiredEnv('TEST_USERNAME'))
      await form.locator('#login-password').fill(requiredEnv('TEST_PASSWORD'))

      const loginResponse = page.waitForResponse(response =>
        new URL(response.url()).pathname === '/api/auth/token' && response.request().method() === 'POST',
      )
      await form.locator('button[type="submit"]').click()
      const response = await loginResponse
      expect(response.ok(), `Tenant login returned HTTP ${response.status()}`).toBe(true)
      await expect(form).not.toBeVisible()
      storage = await context.storageState()
    } finally {
      if (browser.isConnected()) await context.close()
    }
    await use(storage)
  }, { scope: 'worker', timeout: 180_000 }],
  storageState: async ({ tenantStorage }, use) => use(tenantStorage),
})

test.describe.configure({ timeout: 120_000 })
test.use({ actionTimeout: 45_000, navigationTimeout: 45_000 })

test.beforeEach(async ({ page }) => {
  const catalogResponse = page.waitForResponse(isCatalogResponse)
  await page.goto('/tenant/models', { waitUntil: 'domcontentloaded' })
  const response = await catalogResponse
  expect(response.ok(), `Model catalog returned HTTP ${response.status()}`).toBe(true)
  const root = catalog(page)
  await expect(root).toBeVisible()
  await expect(rowFor(root, textModel)).toContainText(textModel.name)
  await expect(rowFor(root, visionModel)).toContainText(visionModel.name)
})

test('应该成功加载页面并显示标题', async ({ page }) => {
  const root = catalog(page)
  await expect(root.getByRole('heading', { level: 2 })).not.toBeEmpty()
  await expect(root.getByRole('button', { name: /刷新|Refresh/i })).toBeVisible()
})

test('应该显示模型列表', async ({ page }) => {
  const root = catalog(page)
  await expect(rowFor(root, textModel)).toHaveCount(1)
  await expect(rowFor(root, visionModel)).toHaveCount(1)
})

test('每个模型应显示 Input 和 Output Credits', async ({ page }) => {
  const root = catalog(page)
  await expect(root.getByRole('columnheader', { name: /输入|Input/i }).first()).toBeVisible()
  await expect(root.getByRole('columnheader', { name: /输出|Output/i }).first()).toBeVisible()
  const cells = rowFor(root, textModel).locator('td.num')
  await expectPrice(cells.nth(0), inputCredits)
  await expectPrice(cells.nth(1), outputCredits)
})

test('应该支持模型搜索功能', async ({ page }) => {
  const root = catalog(page)
  const search = root.getByRole('searchbox')
  await search.fill(textModel.code)
  await expect(tableRows(root)).toHaveCount(1)
  await expect(rowFor(root, textModel)).toContainText(textModel.name)
  await search.fill('audit-e2e-no-such-model')
  await expect(root.locator('.empty')).toBeVisible()
  await expect(tableRows(root)).toHaveCount(0)
  await search.clear()
  await expect(rowFor(root, visionModel)).toBeVisible()
})

test('应该支持筛选功能', async ({ page }) => {
  const root = catalog(page)
  const filter = root.getByRole('combobox')
  await filter.selectOption('yes')
  await expect(rowFor(root, textModel)).toHaveCount(0)
  await expect(rowFor(root, visionModel)).toBeVisible()
  await filter.selectOption('no')
  await expect(rowFor(root, textModel)).toBeVisible()
  await expect(rowFor(root, visionModel)).toHaveCount(0)
  await filter.selectOption('all')
  await expect(rowFor(root, visionModel)).toBeVisible()
})

test('Credits 数值应该是有效的数字格式', async ({ page }) => {
  const cells = rowFor(catalog(page), visionModel).locator('td.num')
  await expect(cells).toHaveCount(4)
  await expectPrice(cells.nth(0), inputCredits)
  await expectPrice(cells.nth(1), outputCredits)
})

test('应该能够刷新页面数据', async ({ page }) => {
  const root = catalog(page)
  const response = page.waitForResponse(isCatalogResponse)
  await root.getByRole('button', { name: /刷新|Refresh/i }).click()
  expect((await response).ok()).toBe(true)
  await expect(rowFor(root, textModel)).toContainText(textModel.name)
  await expect(rowFor(root, visionModel)).toContainText(visionModel.name)
})

test('响应式布局：在不同视口下应正常显示', async ({ page }) => {
  const root = catalog(page)
  await page.setViewportSize({ width: 1280, height: 720 })
  await expect(rowFor(root, textModel)).toBeVisible()
  await page.setViewportSize({ width: 768, height: 1024 })
  await expect(rowFor(root, textModel).or(cardFor(root, textModel))).toBeVisible()
  await page.setViewportSize({ width: 375, height: 667 })
  await expect(cardFor(root, textModel)).toBeVisible()
  await expect(cardFor(root, visionModel)).toBeVisible()
  await expect(root.getByRole('searchbox')).toBeVisible()
})

test('每个模型应有唯一标识符', async ({ page }) => {
  const codes = await catalog(page).locator('tbody .model-code').allTextContents()
  expect(codes).toContain(textModel.code)
  expect(codes).toContain(visionModel.code)
  expect(new Set(codes).size).toBe(codes.length)
})

test('显示的模型价格均为非负数字', async ({ page }) => {
  const cells = await catalog(page).locator('tbody td.num').allTextContents()
  expect(cells.length).toBeGreaterThanOrEqual(8)
  for (const price of cells) {
    expect(price.trim()).toMatch(/^(?:\d+|\d{1,3}(?:[,\u00a0\u202f. ]\d{3})+)$/)
  }
})
