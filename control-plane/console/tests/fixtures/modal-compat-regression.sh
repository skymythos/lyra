#!/usr/bin/env bash
set -euo pipefail

cli="${PLAYWRIGHT_CLI:-playwright-cli}"
session="modal-compat-regression-$$"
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
  if curl --silent --fail "http://127.0.0.1:$fixture_port/tests/fixtures/modal-compat.html" >/dev/null; then break; fi
  sleep 0.1
done
"$cli" -s="$session" open "http://127.0.0.1:$fixture_port/tests/fixtures/modal-compat.html" >/dev/null
"$cli" -s="$session" run-code 'async page => {
  await page.getByRole("button",{name:"Uncontrolled open"}).click();
  const unc=page.getByRole("dialog",{name:"Uncontrolled modal"}); await unc.waitFor();
  if (!(await unc.evaluate(e=>e.getAttribute("aria-describedby") && document.getElementById(e.getAttribute("aria-describedby"))?.textContent==="Uncontrolled description"))) throw Error("description association failed");
  await page.getByRole("button",{name:"Uncontrolled close"}).click(); await unc.waitFor({state:"hidden"});
  await page.getByRole("button",{name:"Custom portal open"}).click();
  const portal=page.getByRole("dialog",{name:"Portal modal"}); await portal.waitFor();
  if (!(await page.locator("#custom-portal").evaluate((e)=>e.querySelector("[role=dialog]") !== null))) throw Error("custom portal container ignored");
  await page.getByRole("button",{name:"Portal close"}).click(); await portal.waitFor({state:"hidden"});
  await page.getByRole("button",{name:"Form trigger"}).click();
  await page.getByRole("button",{name:"Form close"}).click();
  if (await page.getByTestId("submit-count").textContent() !== "0") throw Error("modal action submitted form");
  await page.setViewportSize({width:1440,height:900});
  await page.getByRole("button",{name:"Long dialog open"}).click();
  const long=page.getByRole("dialog",{name:"Long dialog"}); await long.waitFor(); await page.waitForTimeout(400);
  const geometry=await long.evaluate(e=>{const outer=e.closest(".t-dialog"),r=outer.getBoundingClientRect(); return {width:r.width,top:r.top,height:r.height,overflow:getComputedStyle(outer).overflowY}});
  if (Math.abs(geometry.width-960)>2 || geometry.top<15 || geometry.top+geometry.height>884 || geometry.height>869 || geometry.overflow!=="auto") throw Error(`long dialog geometry ${JSON.stringify(geometry)}`);
  await page.getByRole("button",{name:"Long close"}).click(); await long.waitFor({state:"hidden"});
  await page.getByRole("button",{name:"Wide drawer open"}).click();
  const wide=page.getByRole("dialog",{name:"Wide drawer"}); await wide.waitFor(); await page.waitForTimeout(400);
  const drawerRect=await wide.evaluate(e=>e.closest(".t-drawer__content-wrapper").getBoundingClientRect().toJSON());
  if (Math.abs(drawerRect.width-680)>2 || Math.abs(drawerRect.right-1440)>2) throw Error(`right drawer geometry ${JSON.stringify(drawerRect)}`);
  await page.getByRole("button",{name:"Wide drawer close"}).click(); await wide.waitFor({state:"hidden"});
  await page.getByRole("button",{name:"Adapter drawer open"}).click();
  const adapter=page.getByRole("dialog",{name:"Adapter drawer"}); await adapter.waitFor();
  if (!(await adapter.locator("xpath=ancestor::div[contains(@class, \"t-drawer--left\")]").count())) throw Error("drawer position lost");
  await page.getByRole("button",{name:"Adapter drawer close"}).click(); await adapter.waitFor({state:"hidden"});
  await page.getByRole("button",{name:"Sheet open"}).click();
  const sheet=page.getByRole("dialog",{name:"Bottom sheet"}); await sheet.waitFor();
  if (!(await sheet.locator("xpath=ancestor::div[contains(@class, \"t-drawer--bottom\")]").count())) throw Error("sheet position lost");
  await page.getByRole("button",{name:"Sheet close"}).click(); await sheet.waitFor({state:"hidden"});
  for (const drawer of [false,true]) {
    await page.reload(); if(drawer) await page.getByRole("checkbox",{name:"Drawer"}).check();
    await page.getByRole("checkbox",{name:"Cancel outside"}).check();
    await page.getByRole("button",{name:"Controlled open",exact:true}).click();
    const dialog=page.getByRole("dialog",{name:"Controlled modal"}); await dialog.waitFor();
    await page.waitForFunction(() => document.querySelector("[data-testid=focus-lifecycle]")?.textContent !== "0:0");
    if (await page.getByTestId("focus-lifecycle").textContent() !== "1:0") throw Error(`StrictMode autofocus lifecycle not once: ${await page.getByTestId("focus-lifecycle").textContent()}`);
    if (!(await dialog.evaluate(e=>e.getAttribute("aria-labelledby")==="custom-title" && e.getAttribute("aria-describedby")==="custom-description"))) throw Error("custom IDs not associated");
    await page.mouse.click(5,5);
    if (!(await dialog.isVisible()) || await page.getByTestId("outside-count").textContent() !== "1") throw Error("outside cancellation failed");
    await page.getByRole("button",{name:"Open popup"}).click(); await page.getByRole("button",{name:"Popup action"}).focus();
    await page.keyboard.press("Escape"); await page.getByRole("button",{name:"Popup action"}).waitFor({state:"hidden"});
    if (!(await dialog.isVisible())) throw Error("popup Escape closed modal");
    await page.getByRole("button",{name:"Open nested"}).click();
    const nested=page.getByRole("dialog",{name:"Nested modal"}); await nested.waitFor(); await page.keyboard.press("Escape"); await nested.waitFor({state:"hidden"});
    if (!(await dialog.isVisible())) throw Error("nested Escape closed parent");
    await page.getByRole("button",{name:"Open nested"}).click(); await nested.waitFor();
    await page.mouse.click(5,5); await nested.waitFor({state:"hidden"});
    if (!(await dialog.isVisible()) || await page.getByTestId("outside-count").textContent() !== "1") throw Error("nested outside reached parent");
    await page.getByRole("button",{name:"Controlled close"}).click();
    if (!(await page.locator("#custom-title").count())) throw Error("exit animation unmounted immediately");
    await page.locator("button").filter({hasText:/^Controlled open$/}).evaluate(e=>e.click());
    await page.waitForFunction(()=>document.querySelector("[data-testid=focus-lifecycle]")?.textContent === "2:1",null,{timeout:3000});
    await page.getByRole("button",{name:"Controlled close"}).click(); await dialog.waitFor({state:"hidden"}); await page.waitForTimeout(450);
    if (await page.getByTestId("focus-lifecycle").textContent() !== "2:2") throw Error("close autofocus lifecycle not twice");
    if (await page.locator("#custom-title").count()) throw Error("exit animation never unmounted");
    await page.reload(); if(drawer) await page.getByRole("checkbox",{name:"Drawer"}).check();
    const originalOpener=page.getByRole("button",{name:"Controlled open",exact:true}); await originalOpener.click();
    await page.getByRole("button",{name:"Toggle modal"}).click();
    await page.getByRole("button",{name:"Controlled close"}).click(); await page.waitForTimeout(450);
    if (!(await originalOpener.evaluate(e=>document.activeElement===e))) throw Error("dynamic modal lost original opener");
    await page.reload(); if(drawer) await page.getByRole("checkbox",{name:"Drawer"}).check();
    await page.getByRole("checkbox",{name:"Non-modal"}).check(); await page.getByRole("checkbox",{name:"Cancel outside"}).check(); await page.getByRole("button",{name:"Controlled open",exact:true}).click();
    await page.getByRole("button",{name:"Toggle modal"}).click();
    await page.getByRole("button",{name:"First control"}).waitFor();
    if (!(await page.getByRole("dialog",{name:"Controlled modal"}).evaluate(e=>e.getAttribute("aria-modal")==="true"))) throw Error("dynamic modal enable failed");
    await page.getByRole("button",{name:"Toggle modal"}).click();
    await page.getByRole("button",{name:"First control"}).focus();
    await page.getByRole("button",{name:"Controlled open",exact:true}).focus();
    if (await page.getByTestId("focus-count").textContent() !== "1" || !(await page.getByRole("dialog",{name:"Controlled modal"}).isVisible())) throw Error("focus outside cancellation failed");
  }
}'
