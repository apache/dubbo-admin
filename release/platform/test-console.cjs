/*
 * Licensed to the Apache Software Foundation (ASF) under one or more
 * contributor license agreements. See the NOTICE file distributed with
 * this work for additional information regarding copyright ownership.
 * The ASF licenses this file to You under the Apache License, Version 2.0
 * (the "License"); you may not use this file except in compliance with
 * the License. You may obtain a copy of the License at
 *
 *     http://www.apache.org/licenses/LICENSE-2.0
 *
 * Unless required by applicable law or agreed to in writing, software
 * distributed under the License is distributed on an "AS IS" BASIS,
 * WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
 * See the License for the specific language governing permissions and
 * limitations under the License.
 */

// Only run against the disposable test server started by TestStandaloneConsole.
const { chromium } = require('playwright-core')
const { readFileSync } = require('node:fs')
const assert = require('node:assert/strict')

async function main() {
  const origin = process.argv[2]
  assert.match(origin, /^http:\/\/127\.0\.0\.1:\d+$/)
  const browser = await chromium.launch({
    executablePath: process.env.CHROMIUM_PATH || undefined,
    headless: true
  })
  try {
    const context = await browser.newContext({
      baseURL: origin,
      viewport: { width: 1440, height: 960 }
    })
    await context.route('**/*', (route) =>
      new URL(route.request().url()).origin === origin ? route.continue() : route.abort()
    )
    const page = await context.newPage()
    page.setDefaultTimeout(12000)
    const errors = []
    page.on('pageerror', (e) => errors.push(e.name))
    const login = await context.request.post('/api/v1/auth/login', {
      form: { user: 'admin', password: readFileSync(0, 'utf8') },
      maxRedirects: 0
    })
    assert.equal(login.status(), 200)
    assert.equal((await login.json()).data, true)
    const endpoint = '/api/v1/control-plane/targets/local/services/inventory/'
    const awaitStep = async (action, click) => {
      const [res] = await Promise.all([
        page.waitForResponse((res) => new URL(res.url()).pathname === endpoint + action),
        click()
      ])
      assert.equal(res.status(), 200)
      const out = await res.json()
      assert.equal(out.code, 'Success')
      return out.data
    }
    await page.goto('/admin/traffic/xds')
    const confirm = () => page.locator('.ant-modal-footer .ant-btn-primary').click()
    const preview = () => awaitStep('preview', () => page.getByTestId('xds-preview').click())
    const add = page.getByTestId('xds-add-version')
    await add.click()
    await add.click()
    await page.getByTestId('xds-reason').fill('send all traffic to stable')
    const initial = await preview()
    assert.deepEqual(initial.policy.subsets.map((s) => [s.labels.version, s.weight]), [['v1', 100], ['v2', 0]])
    assert.equal(initial.current.number, 0)
    assert.equal((await awaitStep('publish', confirm)).number, 1)
    await page.getByTestId('xds-rollback-0').waitFor()
    const weight = (index) =>
      page.locator(`[data-testid=xds-weight-${index}] input, input[data-testid=xds-weight-${index}]`).first()
    await weight(0).fill('90')
    await weight(1).fill('10')
    const timeout = page
      .locator('[data-testid=xds-timeout] input, input[data-testid=xds-timeout]')
      .first()
    await timeout.fill('750')
    await page.getByTestId('xds-reason').fill('test timeout')
    const plan = await preview()
    assert.deepEqual(plan.policy.subsets.map((s) => s.weight), [90, 10])
    assert.equal(plan.policy.timeoutMillis, 750)
    assert.equal(plan.current.number, 1)
    const written = await awaitStep('publish', confirm)
    assert.equal(written.digest, plan.digest)
    assert.equal(written.number, 2)
    const back = await awaitStep('preview', () => page.getByTestId('xds-rollback-1').click())
    assert.equal(back.current.number, 2)
    assert.deepEqual(back.policy.subsets.map((s) => s.weight), [100, 0])
    const restored = await awaitStep('publish', confirm)
    assert.equal(restored.number, 3)
    await page.getByTestId('xds-rollback-2').waitFor()
    assert.deepEqual(errors, [])
  } finally {
    await browser.close()
  }
}
main().catch((e) => {
  console.error(e)
  process.exitCode = 1
})
