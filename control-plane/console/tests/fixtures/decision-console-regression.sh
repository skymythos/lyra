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
  await page.getByRole("button",{name:"Add provider"}).first().click();
  await page.getByRole("button",{name:/Custom/}).click();
  const provider=page.getByRole("dialog",{name:"Add provider"}); await provider.waitFor();
  await provider.getByRole("button",{name:"Add TypeSafe SystemOne Base URL"}).click();
  await provider.getByLabel("Name",{exact:false}).fill("Fixture TypeSafe");
  await provider.getByRole("textbox",{name:"TypeSafe SystemOne Base URL"}).fill("https://typesafe.example/v1");
  await provider.getByLabel("ApiKey",{exact:false}).fill("test-only");
  await provider.getByRole("button",{name:"Create",exact:true}).click(); await provider.waitFor({state:"hidden"});
  await page.getByRole("dialog",{name:"Provider created"}).getByRole("button",{name:"Later"}).click();
  await page.getByRole("row").filter({hasText:"Fixture TypeSafe"}).getByRole("button",{name:"Edit"}).click();
  const providerEdit=page.getByRole("dialog",{name:"Edit provider"}); await providerEdit.waitFor();
  if (await providerEdit.getByRole("textbox",{name:"TypeSafe SystemOne Base URL"}).inputValue() !== "https://typesafe.example/v1") throw Error("TypeSafe URL round-trip failed");
  await providerEdit.getByRole("button",{name:"Cancel",exact:true}).click(); await providerEdit.waitFor({state:"hidden"});
  await page.getByRole("button",{name:"Models fixture"}).click();
  const row=page.getByRole("row",{name:/GPT-5/}); await row.getByRole("button",{name:"Edit",exact:true}).click();
  const model=page.getByRole("dialog",{name:"Edit model"}); await model.waitFor();
  await model.getByLabel("30-minute cache-write retail price USD/M").fill("0");
  await model.getByLabel("Text cache-write retail price USD/M").fill("0");
  await model.getByLabel("Output USD/M").fill("0");
  await model.getByLabel("Select protocols (none disables all)").check();
  await model.getByLabel("openai_decisions").check();
  await model.getByRole("button",{name:"Save",exact:true}).click(); await model.waitFor({state:"hidden"});
  await row.getByRole("button",{name:"Edit",exact:true}).click(); await model.waitFor();
  if (await model.getByLabel("30-minute cache-write retail price USD/M").inputValue() !== "0" || !(await model.getByLabel("openai_decisions").isChecked())) throw Error("model round-trip failed");
  await model.getByRole("button",{name:"Cancel",exact:true}).click(); await model.waitFor({state:"hidden"});
  await row.getByRole("button",{name:"Expand"}).click();
  const offers=page.getByRole("row").filter({hasText:"APIGO 聚合商"});
  await offers.getByRole("button",{name:"Edit",exact:true}).first().click();
  const offer=page.getByRole("dialog",{name:"Edit provider offer"}); await offer.waitFor();
  await offer.getByLabel("OpenAI Decisions").check();
  await offer.getByLabel("Enable flat pricing").check();
  await offer.getByLabel("Text cache-write purchase price USD/M").fill("0");
  await offer.getByRole("button",{name:"Save",exact:true}).click();
  await offer.getByText("Decision protocols require a positive billable input limit and zero purchase output price.").waitFor();
  await offer.getByLabel("Output Token (USD/M)").fill("0");
  await offer.getByLabel("30-minute cache-write purchase price (USD/M)").fill("00");
  await offer.getByLabel("Max billable input tokens").fill("200");
  await offer.getByRole("button",{name:"Save",exact:true}).click();
  await offer.getByText("Cache-write price must be a non-negative decimal without leading zeros.").waitFor();
  await offer.getByLabel("30-minute cache-write purchase price (USD/M)").fill("0");
  await offer.getByLabel("Max billable input tokens").fill("200");
  await offer.getByRole("button",{name:"Save",exact:true}).click(); await offer.waitFor({state:"hidden"});
  await offers.getByRole("button",{name:"Edit",exact:true}).first().click(); await offer.waitFor();
  if (!(await offer.getByLabel("Enable flat pricing").isChecked()) || await offer.getByLabel("Text cache-write purchase price USD/M").inputValue() !== "0") throw Error("flat pricing round-trip failed");
  if (!(await offer.getByLabel("OpenAI Decisions").isChecked()) || await offer.getByLabel("30-minute cache-write purchase price (USD/M)").inputValue() !== "0" || await offer.getByLabel("Max billable input tokens").inputValue() !== "200") throw Error("offer round-trip failed");
  await offer.getByRole("button",{name:"Cancel",exact:true}).click(); await offer.waitFor({state:"hidden"});
  await row.getByRole("button",{name:"Edit",exact:true}).click(); await model.waitFor();
  await model.getByLabel("Text cache-write retail price USD/M").fill("");
  await model.getByRole("button",{name:"Save",exact:true}).click();
  await model.getByText("A flat-priced offer requires a text cache-write retail price; 0 is valid. Disable flat pricing on the affected offers before clearing it.").waitFor();
  await model.getByLabel("Text cache-write retail price USD/M").fill("0");
  await model.getByLabel("Output USD/M").fill("1"); await model.getByRole("button",{name:"Save",exact:true}).click();
  await model.getByText("Models with decision offers require zero retail output price.").waitFor();
  await model.getByLabel("Output USD/M").fill("0"); await model.getByLabel("30-minute cache-write retail price USD/M").fill("");
  await model.getByRole("button",{name:"Save",exact:true}).click(); await model.getByText("OpenAI Decisions offers require a retail cache-write price.").waitFor();
  await model.getByRole("button",{name:"Cancel",exact:true}).click(); await model.waitFor({state:"hidden"});
  await page.getByRole("button",{name:"Fetch from upstream"}).click();
  const wizard=page.getByRole("dialog",{name:/Import provider catalog/}); await wizard.waitFor();
  await wizard.getByRole("checkbox",{name:"o4-mini"}).check(); await wizard.getByRole("button",{name:/Next/}).click();
  await wizard.getByLabel("OpenAI Decisions").check(); await wizard.getByLabel("Enable flat pricing").check();
  await wizard.getByRole("alert").filter({hasText:"Every upstream tier requires purchase and retail prices. Zero is valid."}).waitFor();
  if (!(await wizard.getByRole("button",{name:"Import 1 models"}).isDisabled())) throw Error("incomplete flat import was allowed");
  await wizard.getByLabel("Text cache-write purchase price USD/M").fill("0"); await wizard.getByLabel("Text cache-write retail price USD/M").fill("0");
  await wizard.getByLabel("Output Token (USD/M)").fill("0");
  await wizard.getByLabel("30-minute cache-write purchase price USD/M").fill("0"); await wizard.getByLabel("Max billable input tokens").fill("200");
  await wizard.getByRole("button",{name:"Import 1 models"}).click(); await wizard.waitFor({state:"hidden"});
  const imported=page.getByRole("row").filter({hasText:"o4-mini"});
  if (!(await imported.innerText()).includes("write $0")) throw Error("imported retail price lost");
  await imported.getByRole("button",{name:"Expand"}).click();
  if (await page.getByText("billable 200",{exact:false}).count() < 2) throw Error("imported ceiling missing");
  await page.getByRole("button",{name:"New model"}).click();
  const manual=page.getByRole("dialog",{name:"Add model"}); await manual.waitFor();
  await manual.getByLabel("Model display name").fill("Manual decision image");
  await page.keyboard.press("Escape");
  await manual.getByRole("combobox",{name:"Provider"}).click();
  await page.getByRole("option",{name:"APIGO 聚合商"}).click();
  await manual.getByLabel("Upstream model").fill("manual-decision-image");
  await manual.getByLabel("OpenAI Decisions").check();
  await manual.getByLabel("Text",{exact:true}).uncheck(); await manual.getByLabel("Image",{exact:true}).check();
  await manual.getByLabel("Output Token (USD/M)").fill("0");
  await manual.getByLabel("30-minute cache-write purchase price (USD/M)").fill("0");
  await manual.getByLabel("30-minute cache-write retail price (USD/M)").fill("0");
  await manual.getByLabel("Max billable input tokens").fill("200");
  await manual.getByRole("button",{name:"Save",exact:true}).click();
  await manual.getByText("Decision models must support text modality.").waitFor();
}'
