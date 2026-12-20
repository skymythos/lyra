#!/usr/bin/env bash
set -euo pipefail

cli="${PLAYWRIGHT_CLI:-playwright-cli}"
session="console-compat-regression-$$"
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
  await provider.getByLabel("Name",{exact:false}).fill("Fixture provider");
  await provider.getByRole("button",{name:"Cancel",exact:true}).click();
  const discard=page.getByRole("dialog",{name:"Discard changes?"}); await discard.waitFor();
  await discard.getByRole("button",{name:"Discard",exact:true}).click(); await discard.waitFor({state:"hidden"});
  await provider.waitFor({state:"hidden"}); await page.waitForTimeout(400);
  await page.getByRole("button",{name:"Routing fixture"}).click();
  await page.getByRole("button",{name:"Create Policy"}).click();
  const routing=page.getByRole("dialog",{name:"Create routing policy"}); await routing.waitFor();
  await routing.getByPlaceholder("e.g. Production high availability").fill("Fixture policy");
  await routing.getByRole("button",{name:"Cancel",exact:true}).click(); await routing.waitFor({state:"hidden"}); await page.waitForTimeout(500);
  const duplicateKeys=[];
  page.on("console", message => {
    if (message.text().includes("Encountered two children with the same key")) duplicateKeys.push(message.text());
  });
  await page.getByRole("button",{name:"Keys fixture"}).click();
  await page.getByRole("button",{name:"Assign API key"}).click();
  const keys=page.getByRole("dialog",{name:"Assign API key"}); await keys.waitFor();
  await keys.getByLabel("Key name",{exact:false}).fill("Fixture key");
  await keys.getByRole("button",{name:"Cancel",exact:true}).click(); await keys.waitFor({state:"hidden"});
  if (duplicateKeys.length) throw Error(duplicateKeys[0]);
}'
