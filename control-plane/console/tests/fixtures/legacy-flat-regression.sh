#!/usr/bin/env bash
set -euo pipefail

cli="${PLAYWRIGHT_CLI:-playwright-cli}"
session="decision-console-regression-$$"
fixture_port="$(node -e 'const s=require("net").createServer();s.listen(0,"127.0.0.1",()=>{console.log(s.address().port);s.close()})')"
LEGACY_FLAT_FIXTURE=1 npx vite --config tests/fixtures/console-compat.config.ts --host 127.0.0.1 --port "$fixture_port" --strictPort >/dev/null 2>&1 &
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
  const row=page.getByRole("row",{name:/GPT-5/});
  await row.getByRole("button",{name:"Edit",exact:true}).click();
  const model=page.getByRole("dialog",{name:"Edit model"}); await model.waitFor();
  await model.getByLabel("Display name").fill("Legacy fixture name");
  await model.getByRole("button",{name:"Save",exact:true}).click(); await model.waitFor({state:"hidden"});
  const input=await page.evaluate(() => window.__lastModelInput);
  if (!input || Object.hasOwn(input,"employee_cache_write_flat_price")) throw Error("untouched null flat price was sent");
  const updated=page.getByRole("row",{name:/Legacy fixture name/});
  await updated.getByRole("button",{name:"Edit",exact:true}).click(); await model.waitFor();
  const flat=model.getByLabel("Text cache-write retail price USD/M");
  await flat.fill("0"); await flat.fill("");
  await model.getByRole("button",{name:"Save",exact:true}).click();
  await model.getByText("Offer pricing contracts were not loaded; the text cache-write retail price cannot be cleared safely.").waitFor();
  await flat.fill("0"); await model.getByRole("button",{name:"Save",exact:true}).click(); await model.waitFor({state:"hidden"});
  const zero=await page.evaluate(() => window.__lastModelInput);
  if (zero.employee_cache_write_flat_price !== "0") throw Error("explicit zero not sent");
}'
