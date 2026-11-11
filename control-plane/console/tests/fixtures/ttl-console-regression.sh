#!/usr/bin/env bash
set -euo pipefail

cli="${PLAYWRIGHT_CLI:-playwright-cli}"
session="decision-console-regression-$$"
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
  if curl --silent --fail "http://127.0.0.1:$fixture_port/tests/fixtures/console-compat.html" >/dev/null; then break; fi
  sleep 0.1
done
"$cli" -s="$session" open "http://127.0.0.1:$fixture_port/tests/fixtures/console-compat.html" >/dev/null
"$cli" -s="$session" run-code 'async page => {
  await page.getByRole("button",{name:"Models fixture"}).click();
  const row=page.getByRole("row",{name:/Claude Sonnet 4.5/});
  await row.getByRole("button",{name:"Edit",exact:true}).click();
  const model=page.getByRole("dialog",{name:"Edit model"}); await model.waitFor();
  await model.getByLabel("Cache-write 5m retail price USD/M").fill("0");
  await model.getByLabel("Cache-write 1h retail price USD/M").fill("2");
  await model.getByRole("button",{name:"Save",exact:true}).click(); await model.waitFor({state:"hidden"});
  await row.getByRole("button",{name:"Expand"}).click();
  const offers=page.getByRole("row").filter({hasText:"APIGO"});
  await offers.getByRole("button",{name:"Edit",exact:true}).first().click();
  const offer=page.getByRole("dialog",{name:"Edit provider offer"}); await offer.waitFor();
  await offer.getByLabel("Price by TTL",{exact:true}).check();
  await offer.getByRole("button",{name:"Save",exact:true}).click();
  await offer.getByText(/Tiered pricing requires purchase and retail prices/).waitFor();
  await offer.getByLabel("Cache-write 5m purchase price USD/M").fill("0");
  await offer.getByLabel("Cache-write 1h purchase price USD/M").fill("1");
  await offer.getByRole("button",{name:"Save",exact:true}).click(); await offer.waitFor({state:"hidden"});
  await offers.getByRole("button",{name:"Edit",exact:true}).first().click(); await offer.waitFor();
  if (!(await offer.getByLabel("Price by TTL",{exact:true}).isChecked()) || await offer.getByLabel("Cache-write 5m purchase price USD/M").inputValue() !== "0") throw Error("TTL price round-trip failed");
  await offer.getByRole("button",{name:"Cancel",exact:true}).click(); await offer.waitFor({state:"hidden"});
  await row.getByRole("button",{name:"Edit",exact:true}).click(); await model.waitFor();
  await model.getByLabel("Cache-write 5m retail price USD/M").fill("");
  await model.getByRole("button",{name:"Save",exact:true}).click();
  await model.getByText("An active tiered offer or unknown contract prevents clearing this retail price.").waitFor();
  await model.getByRole("button",{name:"Cancel",exact:true}).click(); await model.waitFor({state:"hidden"});
  await page.getByRole("button",{name:"Fetch from upstream"}).click();
  const wizard=page.getByRole("dialog",{name:/Import provider catalog/}); await wizard.waitFor();
  await wizard.getByRole("checkbox",{name:"o4-mini"}).check(); await wizard.getByRole("button",{name:/Next/}).click();
  for (const label of ["chat.completions", "embeddings", "generateContent"]) {
    const box=wizard.getByRole("checkbox",{name:label,exact:true});
    if (await box.count() && await box.isChecked()) await box.uncheck();
  }
  await wizard.getByRole("checkbox",{name:"Enable TTL pricing"}).check();
  if (!(await wizard.getByRole("button",{name:"Import 1 models"}).isDisabled())) throw Error("missing TTL prices allowed");
  for (const ttl of ["5m","1h","30m","12h"]) {
    await wizard.getByLabel(`Cache-write ${ttl} purchase price USD/M`).fill("0");
    await wizard.getByLabel(`Cache-write ${ttl} retail price USD/M`).fill("0");
  }
  await wizard.getByRole("button",{name:"Import 1 models"}).click(); await wizard.waitFor({state:"hidden"});
  const imported=page.getByRole("row",{name:/o4-mini/});
  await imported.getByRole("button",{name:"Expand"}).click();
  await page.getByText("12h write $0",{exact:false}).first().waitFor();
}'
