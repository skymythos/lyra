#!/usr/bin/env bash
set -euo pipefail

cli="${PLAYWRIGHT_CLI:-playwright-cli}"
session="profile-compat-regression-$$"
fixture_port="$(node -e 'const s=require("net").createServer();s.listen(0,"127.0.0.1",()=>{console.log(s.address().port);s.close()})')"
npx vite --config tests/fixtures/profile-compat.config.ts --host 127.0.0.1 --port "$fixture_port" --strictPort >/dev/null 2>&1 &
server_pid=$!
cleanup() {
  "$cli" -s="$session" close >/dev/null 2>&1 || true
  kill "$server_pid" 2>/dev/null || true
  wait "$server_pid" 2>/dev/null || true
}
trap cleanup EXIT
for _ in {1..50}; do
  if ! kill -0 "$server_pid" 2>/dev/null; then exit 1; fi
  if curl --silent --fail "http://127.0.0.1:$fixture_port/tests/fixtures/profile-compat.html" >/dev/null; then break; fi
  sleep 0.1
done
"$cli" -s="$session" open "http://127.0.0.1:$fixture_port/tests/fixtures/profile-compat.html" >/dev/null
"$cli" -s="$session" run-code 'async page => {
  await page.setViewportSize({width:1440,height:900});
  await page.getByRole("button",{name:"Edit details"}).click();
  const edit=page.getByRole("dialog",{name:"Edit details"}); await edit.waitFor(); await page.waitForTimeout(400);
  const geometry=await edit.evaluate(e=>({width:e.closest(".t-dialog").getBoundingClientRect().width, font:getComputedStyle(e.querySelector("h2")).fontSize,weight:getComputedStyle(e.querySelector("h2")).fontWeight}));
  if (Math.abs(geometry.width-448)>2 || geometry.font!=="18px" || Number(geometry.weight)<600) throw Error(`desktop geometry ${JSON.stringify(geometry)}`);
  await edit.getByLabel("Name",{exact:false}).fill("Fixture updated");
  await edit.getByRole("button",{name:"Cancel"}).click(); await edit.waitFor({state:"hidden"});
  await page.getByRole("button",{name:"Change password"}).click();
  const password=page.getByRole("dialog",{name:"Change password"}); await password.waitFor();
  await page.keyboard.press("Escape"); await password.waitFor({state:"hidden"});
  await page.setViewportSize({width:375,height:667}); await page.getByRole("button",{name:"Edit details"}).click(); await edit.waitFor(); await page.waitForTimeout(400);
  const mobile=await edit.evaluate(e=>e.closest(".t-dialog").getBoundingClientRect().width);
  if (Math.abs(mobile-343)>2) throw Error(`mobile width ${mobile}`);
}'
