import { Builder, By, until, type WebDriver, type WebElement } from 'selenium-webdriver'
import chrome from 'selenium-webdriver/chrome.js'

// Required: where the stack under test is served, e.g. http://localhost for
// the Docker Compose mock-mode stack. No default, so a missing value fails
// loudly instead of testing the wrong place.
export function baseUrl(): string {
  const url = process.env.E2E_BASE_URL
  if (!url) {
    throw new Error('E2E_BASE_URL is not set. See frontend/e2e/README.md.')
  }
  return url.replace(/\/$/, '')
}

const WAIT_MS = 10_000

export async function startBrowser(): Promise<WebDriver> {
  const options = new chrome.Options()
  options.windowSize({ width: 1280, height: 900 })
  // Headless unless E2E_HEADED=1, which opens a visible window for debugging.
  if (process.env.E2E_HEADED !== '1') options.addArguments('--headless=new')
  return new Builder().forBrowser('chrome').setChromeOptions(options).build()
}

// XPath string literal that is safe for any text, including quotes.
function xpathLiteral(text: string): string {
  if (!text.includes("'")) return `'${text}'`
  if (!text.includes('"')) return `"${text}"`
  return `concat('${text.split("'").join(`', "'", '`)}')`
}

export function buttonNamed(name: string): By {
  const n = xpathLiteral(name)
  return By.xpath(`//button[normalize-space()=${n} or @aria-label=${n}]`)
}

export function labelled(label: string): By {
  return By.css(`[aria-label="${label.replace(/"/g, '\\"')}"]`)
}

// The innermost element whose full text contains `text`. Matches across
// child nodes, e.g. React rendering `Service "{name}" created` as three nodes.
export function textContaining(text: string): By {
  const t = xpathLiteral(text)
  return By.xpath(`//*[contains(normalize-space(.), ${t}) and not(*[contains(normalize-space(.), ${t})])]`)
}

export async function find(driver: WebDriver, locator: By, timeout = WAIT_MS): Promise<WebElement> {
  const el = await driver.wait(until.elementLocated(locator), timeout)
  await driver.wait(until.elementIsVisible(el), timeout)
  return el
}

export async function click(driver: WebDriver, locator: By, timeout = WAIT_MS): Promise<void> {
  const el = await find(driver, locator, timeout)
  await driver.wait(until.elementIsEnabled(el), timeout)
  await el.click()
}

export async function gone(driver: WebDriver, locator: By, timeout = WAIT_MS): Promise<void> {
  await driver.wait(async () => (await driver.findElements(locator)).length === 0, timeout)
}

export async function pathIs(driver: WebDriver, path: string, timeout = WAIT_MS): Promise<void> {
  await driver.wait(async () => new URL(await driver.getCurrentUrl()).pathname === path, timeout)
}
