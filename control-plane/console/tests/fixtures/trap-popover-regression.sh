#!/usr/bin/env bash
set -euo pipefail

cli="${PLAYWRIGHT_CLI:-playwright-cli}"
session="trap-popover-regression-$$"
fixture_port="$(node -e 'const s=require("net").createServer();s.listen(0,"127.0.0.1",()=>{console.log(s.address().port);s.close()})')"
npx vite --config tests/fixtures/console-compat.config.ts --host 127.0.0.1 --port "$fixture_port" --strictPort >/dev/null 2>&1 &
server_pid=$!
cleanup() {
  "$cli" -s="$session" close >/dev/null 2>&1 || true
  kill "$server_pid" 2>/dev/null || true
  wait "$server_pid" 2>/dev/null || true
}
trap cleanup EXIT
for _ in {1..50}; do
  if ! kill -0 "$server_pid" 2>/dev/null; then exit 1; fi
  if curl --silent --fail "http://127.0.0.1:$fixture_port/tests/fixtures/trap-popover.html" >/dev/null; then break; fi
  sleep 0.1
done
"$cli" -s="$session" open "http://127.0.0.1:$fixture_port/tests/fixtures/trap-popover.html" >/dev/null
"$cli" -s="$session" run-code 'async page => {
  for (const name of ["Choose time range","Choose model"]) {
    await page.reload(); const trigger=page.getByRole("button",{name,exact:true}).first(); await trigger.click();
    const popup=page.getByRole("dialog",{name:name === "Choose time range" ? "Time range" : "Choose model"}); await popup.waitFor();
    if (!(await popup.evaluate(e=>e.closest(".t-popup")!==null))) throw Error(`${name} not TDesign Popup`);
    await page.waitForTimeout(250);
    if (!(await popup.evaluate(e=>e.contains(document.activeElement)))) throw Error(`${name} did not focus popup`);
    await page.keyboard.press("Tab");
    if (!(await popup.evaluate(e=>e.contains(document.activeElement)))) throw Error(`${name} Tab escaped popup`);
    await page.keyboard.press("Escape"); await popup.waitFor({state:"hidden"});
    if (!(await trigger.evaluate(e=>document.activeElement===e))) throw Error(`${name} did not restore focus`);
    await page.getByRole("button",{name:"Open outer"}).click();
    const outer=page.getByRole("dialog",{name:"Outer dialog"}); await outer.waitFor();
    await outer.getByRole("button",{name,exact:true}).click();
    const nested=page.getByRole("dialog",{name:name === "Choose time range" ? "Time range" : "Choose model"}); await nested.waitFor();
    await page.keyboard.press("Escape"); await nested.waitFor({state:"hidden"});
    if (!(await outer.isVisible())) throw Error(`${name} Escape closed parent`);
    await page.keyboard.press("Escape"); await outer.waitFor({state:"hidden"});
    await trigger.click(); await popup.waitFor(); await page.mouse.click(2,2); await popup.waitFor({state:"hidden"});
    await trigger.click(); await popup.waitFor();
    if (name === "Choose time range") {
      await popup.getByRole("button",{name:"Last 1 day"}).click(); await popup.waitFor({state:"hidden"});
    } else {
      const search=popup.getByLabel("Search manufacturer or model"); await search.fill("fixture");
      if (await search.inputValue() !== "fixture") throw Error("model search lost input");
      await search.fill("beta-two");
      await popup.getByRole("option",{name:"beta-two"}).click(); await popup.waitFor({state:"hidden"});
      if (await page.getByTestId("selection").textContent() !== "provider-b:beta-two") throw Error("model selection callback incorrect");
    }
  }
}'
