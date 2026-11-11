#!/usr/bin/env bash
set -euo pipefail

cli="${PLAYWRIGHT_CLI:-playwright-cli}"
session="decision-console-regression-$$"
fixture_port="$(node -e 'const s=require("net").createServer();s.listen(0,"127.0.0.1",()=>{console.log(s.address().port);s.close()})')"
LEGACY_TTL_FIXTURE=1 npx vite --config tests/fixtures/console-compat.config.ts --host 127.0.0.1 --port "$fixture_port" --strictPort >/dev/null 2>&1 &
server_pid=$!
cleanup() {
  "$cli" -s="$session" close >/dev/null 2>&1 || true
  kill "$server_pid" 2>/dev/null || true
  wait "$server_pid" 2>/dev/null || true
}
trap cleanup EXIT
for _ in {1..50}; do
  if ! kill -0 "$server_pid" 2>/dev/null; then exit 1; fi
  if curl --silent --fail "http://127.0.0.1:$fixture_port/tests/fixtures/console-compat.html" >/dev/null; then break; fi
  sleep 0.1
done
"$cli" -s="$session" open "http://127.0.0.1:$fixture_port/tests/fixtures/console-compat.html" >/dev/null
"$cli" -s="$session" run-code 'async page => {
  await page.getByRole("button",{name:"Models fixture"}).click();
  const row=page.getByRole("row",{name:/Claude Sonnet 4.5/});
  await row.getByRole("button",{name:"Edit",exact:true}).click();
  const model=page.getByRole("dialog",{name:"Edit model"}); await model.waitFor();
  if (!(await model.getByLabel("Cache-write 5m retail price USD/M").isDisabled())) throw Error("legacy TTL editor enabled");
  await model.getByLabel("Display name").fill("Legacy TTL name");
  await model.getByRole("button",{name:"Save",exact:true}).click(); await model.waitFor({state:"hidden"});
  const input=await page.evaluate(() => window.__lastModelInput);
  if (!input || Object.keys(input).some(k => /^employee_cache_write_(5m|1h|30m|12h)_price$/.test(k))) throw Error("unloaded TTL fields sent");
  const updated=page.getByRole("row",{name:/Legacy TTL name/}); await updated.getByRole("button",{name:"Expand"}).click();
  await page.getByRole("row").filter({hasText:"APIGO"}).getByRole("button",{name:"Edit",exact:true}).first().click();
  const offer=page.getByRole("dialog",{name:"Edit provider offer"}); await offer.waitFor();
  if (!(await offer.getByLabel("Price by TTL",{exact:true}).isDisabled())) throw Error("legacy TTL offer editor enabled");
}'
