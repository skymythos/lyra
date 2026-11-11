#!/usr/bin/env bash
set -euo pipefail

cli="${PLAYWRIGHT_CLI:-playwright-cli}"
session="modal-tdesign-regression-$$"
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
  if curl --silent --fail "http://127.0.0.1:$fixture_port/tests/fixtures/modal-tdesign.html" >/dev/null; then break; fi
  sleep 0.1
done
"$cli" -s="$session" open "http://127.0.0.1:$fixture_port/tests/fixtures/modal-tdesign.html" >/dev/null
"$cli" -s="$session" run-code 'async page => {
  for (const kind of ["dialog", "drawer"]) {
    await page.reload();
    if (kind === "drawer") await page.getByRole("checkbox", {name:"Drawer"}).check();
    await page.getByRole("button", {name:"Open", exact:true}).click();
    await page.getByRole("button", {name:"First modal"}).waitFor();
    await page.getByRole("button", {name:"Open popup"}).click();
    const action=page.getByRole("button", {name:"Popup action"}); await action.waitFor(); await action.focus();
    if (!(await action.evaluate(e=>e===document.activeElement))) throw Error(`${kind} popup focus failed`);
    await page.keyboard.press("Escape"); await action.waitFor({state:"hidden"});
    if (!(await page.getByRole("dialog", {name:"Fixture surface"}).isVisible())) throw Error(`${kind} closed with popup`);
    await page.keyboard.press("Escape"); await page.getByRole("dialog", {name:"Fixture surface"}).waitFor({state:"hidden"});
    await page.reload(); if (kind === "drawer") await page.getByRole("checkbox", {name:"Drawer"}).check();
    await page.getByRole("checkbox", {name:"Non-modal"}).check();
    await page.getByRole("button", {name:"Open",exact:true}).click();
    await page.getByRole("button", {name:"Outside 0"}).click({timeout:3000});
    await page.getByRole("button", {name:"Outside 1"}).waitFor();
    await page.reload(); if(kind === "drawer") await page.getByRole("checkbox", {name:"Drawer"}).check();
    await page.getByRole("checkbox", {name:"Cancel autofocus"}).check();
    const opener=page.getByRole("button", {name:"Open",exact:true});
    await opener.evaluate(e => e.style.setProperty("pointer-events", "auto", "important"));
    await opener.click();
    await page.waitForTimeout(500);
    const rawOpener = page.locator("#root > button").filter({hasText:/^Open$/});
    if (!(await rawOpener.evaluate(e=>document.activeElement===e))) throw Error(`${kind} cancelled autofocus failed`);
    if (await rawOpener.evaluate(e=>getComputedStyle(e).pointerEvents) !== "none") throw Error(`${kind} opener still clickable`);
    await page.keyboard.press("Tab");
    if (!(await page.getByRole("button", {name:"First modal"}).evaluate(e=>document.activeElement===e))) throw Error(`${kind} Tab did not enter modal`);
    await page.keyboard.press("Escape"); await page.getByRole("dialog", {name:"Fixture surface"}).waitFor({state:"hidden"});
    if (!(await rawOpener.evaluate(e=>document.activeElement===e && e.style.getPropertyValue("pointer-events")==="auto" && e.style.getPropertyPriority("pointer-events")==="important"))) throw Error(`${kind} opener did not restore`);
  }
}'
