#!/usr/bin/env bash
set -euo pipefail

cli="${PLAYWRIGHT_CLI:-playwright-cli}"
session="tdesign-focus-patch-$$"
fixture_port="$(node -e 'const s=require("net").createServer();s.listen(0,"127.0.0.1",()=>{console.log(s.address().port);s.close()})')"
npx vite --config tests/fixtures/vite.config.ts --host 127.0.0.1 --port "$fixture_port" --strictPort --force >/dev/null 2>&1 &
server_pid=$!
cleanup() {
  "$cli" -s="$session" close >/dev/null 2>&1 || true
  kill "$server_pid" 2>/dev/null || true
  wait "$server_pid" 2>/dev/null || true
}
trap cleanup EXIT
for _ in {1..50}; do
  if ! kill -0 "$server_pid" 2>/dev/null; then exit 1; fi
  if curl --silent --fail "http://127.0.0.1:$fixture_port/tests/fixtures/tdesign-focus-patch.html" >/dev/null; then break; fi
  sleep 0.1
done
"$cli" -s="$session" open "http://127.0.0.1:$fixture_port/tests/fixtures/tdesign-focus-patch.html" >/dev/null
"$cli" -s="$session" run-code 'async page => {
  for (const variant of ["CJS", "ES"]) {
    const events = () => page.getByTestId(`${variant}-events`).textContent();
    const expectEvent = async name => page.waitForFunction(([variant, name]) => document.querySelector(`[data-testid="${variant}-events"]`)?.textContent?.split("|").includes(name), [variant, name], {timeout:3000});
    for (const kind of ["dialog", "drawer"]) {
      await page.reload();
      const trigger = page.getByRole("button", {name:`Open ${variant} ${kind}`});
      await trigger.click();
      const surface = page.getByRole("dialog", {name:`${variant} ${kind}`});
      await surface.waitFor({timeout:3000});
      await page.waitForTimeout(500);
      if (!(await trigger.evaluate(e => document.activeElement === e))) throw Error(`${variant} ${kind} stole focus`);
      await page.getByRole("textbox", {name:`${variant} ${kind} field`}).focus();
      await page.keyboard.press("Escape");
      await expectEvent(`${kind}-before`);
      if (kind === "dialog") await expectEvent("dialog-closed");
      await page.waitForTimeout(400);
      if (await surface.isVisible()) throw Error(`${variant} ${kind} remained visible`);
      if (kind === "drawer") {
        const drawer = page.locator(".t-drawer").filter({has: page.locator(`[aria-label="${variant} drawer"]`)});
        if (!(await drawer.locator(".t-drawer__mask").evaluate(e => e.classList.contains("t-drawer-fade-exit-done")))) throw Error(`${variant} drawer mask exit did not complete`);
        if (await drawer.evaluate(e => e.classList.contains("t-drawer--open"))) throw Error(`${variant} drawer open class remains`);
      }
      if (await page.locator(`[aria-label="${variant} ${kind}"]`).count() !== 1) throw Error(`${variant} ${kind} did not remain mounted`);
      if ((await events()).split("|").filter(e => e === `${kind}-close`).length !== 1) throw Error(`${variant} ${kind} close count`);
    }
    for (const nestedKind of ["dialog", "drawer"]) {
      await page.reload();
      await page.getByRole("button", {name:`Open ${variant} dialog`}).click();
      await page.getByRole("button", {name:`Open ${variant} nested ${nestedKind}`}).click();
      await page.getByRole("textbox", {name:`${variant} nested ${nestedKind === "dialog" ? "" : "drawer "}field`}).focus();
      await page.keyboard.press("Escape");
      await expectEvent(nestedKind === "dialog" ? "nested-closed" : "nested-drawer-before");
      await page.waitForTimeout(400);
      if (!(await page.getByRole("dialog", {name:`${variant} dialog`}).isVisible())) throw Error(`${variant} nested ${nestedKind} closed parent`);
      if ((await events()).split("|").includes("dialog-close")) throw Error(`${variant} nested ${nestedKind} invoked parent close`);
      await page.getByRole("textbox", {name:`${variant} dialog field`}).focus();
      await page.keyboard.press("Escape");
      await expectEvent("dialog-closed");
    }
    await page.reload();
    await page.getByRole("checkbox", {name:`${variant} disable escape`}).check();
    await page.getByRole("button", {name:`Open ${variant} dialog`}).click();
    await page.getByRole("button", {name:`Open ${variant} nested drawer`}).click();
    await page.getByRole("textbox", {name:`${variant} nested drawer field`}).fill("test");
    await page.keyboard.press("Escape");
    await expectEvent("nested-drawer-esc");
    await expectEvent("dialog-esc");
    if ((await events()).includes("-close")) throw Error(`${variant} disabled Escape closed a layer`);
    if (!(await page.getByRole("dialog", {name:`${variant} nested drawer`}).isVisible())) throw Error(`${variant} disabled Escape hid drawer`);
  }
}'
