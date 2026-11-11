#!/usr/bin/env bash
set -euo pipefail

cli="${PLAYWRIGHT_CLI:-playwright-cli}"
session="decision-atomic-regression-$$"
fixture_port="$(node -e 'const s=require("net").createServer();s.listen(0,"127.0.0.1",()=>{console.log(s.address().port);s.close()})')"
DECISION_REAL_FIXTURE=1 npx vite --config tests/fixtures/console-compat.config.ts --host 127.0.0.1 --port "$fixture_port" --strictPort >/dev/null 2>&1 &
server_pid=$!
cleanup() {
  "$cli" -s="$session" close >/dev/null 2>&1 || true
  kill "$server_pid" 2>/dev/null || true
  wait "$server_pid" 2>/dev/null || true
}
trap cleanup EXIT
for _ in {1..50}; do
  if ! kill -0 "$server_pid" 2>/dev/null; then exit 1; fi
  if curl --silent --fail "http://127.0.0.1:$fixture_port/tests/fixtures/decision-atomic.html" >/dev/null; then break; fi
  sleep 0.1
done
"$cli" -s="$session" open "http://127.0.0.1:$fixture_port/tests/fixtures/decision-atomic.html" >/dev/null
"$cli" -s="$session" run-code 'async page => {
  await page.getByRole("button",{name:"Models fixture"}).click();
  await page.getByRole("button",{name:"New model"}).click();
  const d=page.getByRole("dialog",{name:"Add model"}); await d.waitFor();
  await d.getByLabel("Model display name").fill("Atomic Decision");
  await page.keyboard.press("Escape");
  await d.getByRole("combobox",{name:"Provider"}).click(); await page.getByRole("option",{name:"Fixture Provider"}).click();
  await d.getByLabel("Upstream model").fill("atomic-decision");
  await d.getByLabel("OpenAI Decisions").check();
  await d.getByLabel("Image",{exact:true}).check();
  await d.getByLabel("Output Token (USD/M)").fill("0");
  await d.getByLabel("30-minute cache-write purchase price (USD/M)").fill("0");
  await d.getByLabel("30-minute cache-write retail price (USD/M)").fill("0.25");
  await d.getByLabel("Max billable input tokens").fill("200");
  await d.getByRole("button",{name:"Save",exact:true}).click();
  await page.waitForFunction(()=>window.__calls.some(x=>x.url.includes("/supply/providers/import")));
  const calls=await page.evaluate(()=>window.__calls);
  if (calls.some(x=>x.url.includes("/supply/models/upsert") || x.url.includes("/supply/model-offers/upsert"))) throw Error("non-atomic upsert sent");
  const request=calls.find(x=>x.url.includes("/supply/providers/import")); const model=request.body.models[0];
  if (model.model_slug!=="atomic-decision" || model.model_display_name!=="Atomic Decision" || JSON.stringify(model.model_modalities)!==JSON.stringify(["text","image"]) || model.employee_cache_write_price!=="0.25" || model.cache_write_price!=="0" || model.max_billable_input_tokens!==200) throw Error(`atomic wire mismatch ${JSON.stringify(model)}`);
  if (await page.getByText("Atomic Decision",{exact:true}).count()) throw Error("failed import created model in page");
}'
