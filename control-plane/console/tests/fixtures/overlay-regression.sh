#!/usr/bin/env bash
set -euo pipefail

# Set PLAYWRIGHT_CLI to the Playwright CLI executable when it is not on PATH.
cli="${PLAYWRIGHT_CLI:-playwright-cli}"
session="overlay-regression-$$"
fixture_port="$(node -e 'const s=require("net").createServer();s.listen(0,"127.0.0.1",()=>{console.log(s.address().port);s.close()})')"
npx vite --config tests/fixtures/vite.config.ts --host 127.0.0.1 --port "$fixture_port" --strictPort >/dev/null 2>&1 &
server_pid=$!
cleanup() {
  "$cli" -s="$session" close >/dev/null 2>&1 || true
  kill "$server_pid" 2>/dev/null || true
  wait "$server_pid" 2>/dev/null || true
}
trap cleanup EXIT
for _ in {1..50}; do
  if ! kill -0 "$server_pid" 2>/dev/null; then exit 1; fi
  if curl --silent --fail "http://127.0.0.1:$fixture_port/tests/fixtures/overlays.html" >/dev/null; then break; fi
  sleep 0.1
done
"$cli" -s="$session" open "http://127.0.0.1:$fixture_port/tests/fixtures/overlays.html" >/dev/null
"$cli" -s="$session" run-code 'async page => {
  const preferences = page.getByRole("button", {name:"Preferences"});
  await preferences.focus();
  await page.keyboard.press("ArrowDown");
  const preferenceMenu = page.getByRole("menu", {name:"Preferences"});
  await preferenceMenu.waitFor();
  if (!(await preferenceMenu.locator("xpath=ancestor::*[contains(@class, \"t-popup\")]").count())) throw Error("Preferences did not use TDesign");
  if (await page.getByRole("menuitemradio", {name:"Light"}).getAttribute("aria-checked") !== "true") throw Error("Incorrect initial preference");
  await page.waitForTimeout(200);
  await page.keyboard.press("End");
  await page.keyboard.press(" ");
  await preferenceMenu.waitFor({state:"hidden"});
  await preferences.click();
  if (await page.getByRole("menuitemradio", {name:"Dark"}).getAttribute("aria-checked") !== "true") throw Error("Preference did not update");
  await page.keyboard.press("Escape");
  await preferenceMenu.waitFor({state:"hidden"});
  await page.getByRole("button", {name:"Popover"}).click();
  await page.getByRole("button", {name:"Tooltip"}).hover();
  await page.getByRole("tooltip").waitFor();
  await page.getByRole("button", {name:"Open dialog"}).click();
  const dialog = page.getByRole("dialog", {name:"Details"});
  await dialog.waitFor({timeout:3000});
  await page.keyboard.press("Escape");
  await dialog.waitFor({state:"hidden", timeout:3000});
  await page.getByRole("button", {name:"Menu"}).click();
  const accountMenu = page.getByRole("menu", {name:"Menu"});
  await accountMenu.waitFor();
  if (!(await accountMenu.getByText("Account header").isVisible())) throw Error("Account header is missing");
  if (!(await accountMenu.locator("xpath=ancestor::*[contains(@class, \"t-popup\")]").count())) throw Error("Account menu did not use TDesign");
  await page.getByRole("button", {name:"Unmount"}).click();
  if (!(await page.getByRole("button", {name:"Popover"}).isVisible())) throw Error("Nested menu click passed through");
  await page.getByRole("button", {name:"Menu"}).click();
  await page.getByRole("menu", {name:"Menu"}).waitFor();
  await page.keyboard.press("Escape");
  await page.waitForFunction(() => window.overlayFixture().count === 1, {timeout:3000});
  await page.keyboard.press("Escape");
  await page.waitForFunction(() => window.overlayFixture().count === 0, {timeout:3000});
  await page.reload();
  await page.getByRole("button", {name:"Popover"}).click();
  await page.getByRole("button", {name:"Tooltip"}).hover();
  await page.getByRole("tooltip").waitFor();
  await page.getByRole("button", {name:"Outside action 0"}).click();
  await page.getByRole("button", {name:"Outside action 1"}).waitFor();
  await page.waitForFunction(() => window.overlayFixture().count === 0, {timeout:3000});
}'
