import { afterAll, beforeAll, describe, expect, it } from 'vitest'
import { By, Key, type WebDriver } from 'selenium-webdriver'
import {
  baseUrl,
  buttonNamed,
  click,
  find,
  gone,
  labelled,
  pathIs,
  startBrowser,
  textContaining,
} from './browser'

// One walk through the signed-in app, against a real stack in mock mode:
// demo sign-in, add a monitor, search, a real heartbeat, the monitor page,
// Settings, delete, and an expired session. Steps share state and run in order.

const PREFIX = 'e2e-'
const name = `${PREFIX}${Date.now()}`
const DIALOG = By.css('[role="dialog"]')
// The dashboard polls every 10 s; allow two polls for a status change.
const POLL_WAIT_MS = 25_000

let driver: WebDriver
let apiKey = ''

const card = (monitorName: string) => labelled(`View ${monitorName} monitor`)

// Rendered text, lower-cased: Selenium returns text as displayed, and the
// status badge is upper-cased by CSS.
async function cardText(monitorName: string): Promise<string> {
  return (await (await find(driver, card(monitorName))).getText()).toLowerCase()
}

async function openDashboard() {
  await driver.get(`${baseUrl()}/dashboard`)
  await find(driver, By.xpath("//*[normalize-space()='Your Services']"))
}

async function search(text: string) {
  const box = await find(driver, labelled('Search services'))
  await box.sendKeys(Key.chord(Key.COMMAND, 'a'), Key.chord(Key.CONTROL, 'a'), Key.BACK_SPACE)
  if (text) await box.sendKeys(text)
}

async function deleteMonitor(monitorName: string) {
  await click(driver, labelled(`Actions for ${monitorName}`))
  await click(driver, By.xpath("//*[@role='menuitem' or self::button][normalize-space()='Delete']"))
  const dialog = await find(driver, DIALOG)
  await dialog.findElement(By.id('delete-confirm')).sendKeys(monitorName)
  await dialog.findElement(By.xpath(".//button[normalize-space()='Delete']")).click()
  await gone(driver, DIALOG)
  await gone(driver, card(monitorName))
}

// The demo account is shared across runs and has a 5-monitor limit, so remove
// monitors a previous, interrupted run may have left behind.
async function removeLeftovers() {
  await search(PREFIX)
  // Wait for the debounced search to apply: every card shown is a leftover,
  // or the list says nothing matches.
  await driver.wait(async () => {
    if ((await driver.findElements(textContaining('No services match'))).length) return true
    const labels = await Promise.all(
      (await driver.findElements(By.css('[aria-label^="View "]'))).map((el) => el.getAttribute('aria-label')),
    )
    return labels.length > 0 && labels.every((l) => l?.startsWith(`View ${PREFIX}`))
  }, 10_000)
  const cards = await driver.findElements(By.css(`[aria-label^="View ${PREFIX}"]`))
  const names: string[] = []
  for (const el of cards) {
    const label = await el.getAttribute('aria-label')
    if (label) names.push(label.replace(/^View /, '').replace(/ monitor$/, ''))
  }
  for (const leftover of names) await deleteMonitor(leftover)
  await search('')
}

beforeAll(async () => {
  baseUrl() // fail fast if the target is not configured
  driver = await startBrowser()
})

afterAll(async () => {
  await driver?.quit()
})

describe('DogGO in the browser', () => {
  it('signs in with the local demo account', async () => {
    await driver.get(`${baseUrl()}/login`)
    await click(driver, buttonNamed('Open local demo'))
    await pathIs(driver, '/dashboard')
    await find(driver, By.xpath("//*[normalize-space()='Your Services']"))
    await removeLeftovers()
  })

  it('adds a monitor and shows its API key once', async () => {
    await click(driver, buttonNamed('+ Add Service'))
    const dialog = await find(driver, DIALOG)
    await dialog.findElement(By.id('srv-name')).sendKeys(name)
    await dialog.findElement(By.xpath(".//button[normalize-space()='Create']")).click()

    await find(driver, textContaining(`Service "${name}" created`))
    apiKey = (await (await find(driver, By.css('[role="dialog"] code'))).getText()).trim()
    expect(apiKey).toMatch(/^[0-9a-f-]{36}$/)

    await click(driver, buttonNamed('Done'))
    await gone(driver, DIALOG)
    expect(await cardText(name)).toContain('pending')
  })

  it('filters the list by search, and says when nothing matches', async () => {
    await search(name)
    await find(driver, card(name))
    await search(`${name}-no-such-monitor`)
    await find(driver, textContaining('No services match your search.'))
    await search('')
    await find(driver, card(name))
  })

  it('turns Active after a real heartbeat', async () => {
    const res = await fetch(`${baseUrl()}/api/heartbeat`, {
      method: 'POST',
      headers: { Authorization: `Bearer ${apiKey}` },
    })
    expect(res.status).toBe(200)
    await driver.wait(
      async () => (await cardText(name)).includes('active'),
      POLL_WAIT_MS,
    )
  })

  it('opens the monitor page with its event log', async () => {
    await click(driver, card(name))
    await driver.wait(async () => (await driver.getCurrentUrl()).includes('/monitor/'), 10_000)
    await find(driver, By.xpath(`//h1[normalize-space()=${JSON.stringify(name)}]`))
    await find(driver, textContaining('First ping'))
  })

  it('opens and closes Settings from the account menu', async () => {
    await click(driver, By.css('header button[aria-expanded]'))
    await click(driver, By.xpath("//*[@role='menuitem' or self::button][normalize-space()='Settings']"))
    const dialog = await find(driver, DIALOG)
    await find(driver, By.xpath("//*[@role='dialog']//*[normalize-space()='Display name']"))
    await dialog.findElement(By.css('[aria-label="Close"]')).click()
    await gone(driver, DIALOG)
  })

  it('deletes the monitor', async () => {
    await openDashboard()
    await deleteMonitor(name)
  })

  it('sends an expired session back to sign in', async () => {
    await openDashboard()
    await driver.manage().deleteAllCookies()
    // Any API call now gets a 401; changing the sort triggers one.
    const sort = await find(driver, labelled('Sort services'))
    await sort.findElement(By.css('option[value="name"]')).click()
    await find(driver, buttonNamed('Open local demo'))
    expect(new URL(await driver.getCurrentUrl()).pathname).not.toBe('/dashboard')
  })
})
