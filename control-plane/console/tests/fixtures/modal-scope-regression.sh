#!/usr/bin/env bash
set -euo pipefail

cli="${PLAYWRIGHT_CLI:-playwright-cli}"
session="modal-scope-regression-$$"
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
  if curl --silent --fail "http://127.0.0.1:$fixture_port/tests/fixtures/modal-scope.html" >/dev/null; then break; fi
  sleep 0.1
done
"$cli" -s="$session" open "http://127.0.0.1:$fixture_port/tests/fixtures/modal-scope.html" >/dev/null
"$cli" -s="$session" run-code 'async page => {
  await page.evaluate(() => {
    const parent = document.createElement("div"), button = document.createElement("button");
    button.textContent = "bridge parent"; parent.append(button); document.body.append(parent);
    const parentId = Symbol("parent"), childId = Symbol("child");
    const unparent = window.registerOverlay(document, {id:parentId, surface:parent});
    const scope = window.openModalScope({surface:parent, overlayId:parentId});
    const popup = document.createElement("div"), action = document.createElement("button");
    action.textContent="popup action"; popup.append(action); document.body.append(popup);
    const unpopup = window.registerOverlay(document, {id:childId, parentId, surface:popup});
    if (popup.hasAttribute("inert") || popup.closest("[inert]")) throw Error("dynamic popup inert");
    action.focus(); if (document.activeElement !== action) throw Error("dynamic popup focus rejected");
    let parentEsc=0, childEsc=0;
    const unparentEsc=window.registerModalEscape(document,parentId,()=>parentEsc++);
    const unchildEsc=window.registerModalEscape(document,childId);
    action.dispatchEvent(new KeyboardEvent("keydown", {key:"Escape", bubbles:true}));
    if (parentEsc || childEsc) throw Error("disabled top Escape reached lower layer");
    unchildEsc();
    const unchildEsc2=window.registerModalEscape(document,childId,()=>childEsc++);
    action.dispatchEvent(new KeyboardEvent("keydown", {key:"Escape", bubbles:true}));
    if (parentEsc || childEsc !== 1) throw Error("top Escape arbitration failed");
    unchildEsc2();
    const childScope = window.openModalScope({surface:popup, overlayId:childId});
    if (document.activeElement !== action) throw Error("nested modal focus failed");
    childScope.close();
    if (document.activeElement !== action) throw Error("nested modal opener restore failed");
    unparentEsc();
    const childFirst = window.registerModalEscape(document, childId, () => { childEsc++; unpopup(); });
    const parentLast = window.registerModalEscape(document,parentId,()=>parentEsc++);
    action.dispatchEvent(new KeyboardEvent("keydown", {key:"Escape", bubbles:true}));
    if (parentEsc || childEsc !== 2) throw Error("event changed owners after child closed");
    childFirst(); unpopup(); popup.remove();
    button.focus(); if (document.activeElement !== button) throw Error("focus not restored after popup");
    button.dispatchEvent(new KeyboardEvent("keydown", {key:"Escape", bubbles:true}));
    if (parentEsc !== 1) throw Error("parent Escape after child removal failed");
    parentLast(); scope.close(); unparent(); parent.remove();
  });
  await page.evaluate(() => {
    const opener=document.createElement("button"), first=document.createElement("div"), second=document.createElement("div");
    let clicks=0; opener.addEventListener("click",()=>clicks++); opener.style.setProperty("pointer-events","auto","important");
    document.body.append(opener,first,second); opener.focus();
    const a=window.openModalScope({surface:first,onOpenAutoFocus:e=>e.preventDefault()});
    const b=window.openModalScope({surface:second,onOpenAutoFocus:e=>e.preventDefault()});
    opener.click(); opener.dispatchEvent(new MouseEvent("click",{bubbles:true,cancelable:true}));
    if (clicks) throw Error("programmatic click activated background opener");
    Object.assign(window,{isolatedOpener:opener, isolatedFirst:a, isolatedSecond:b, isolatedRoots:[first,second], isolatedClicks:()=>clicks});
  });
  await page.keyboard.press("Enter"); await page.keyboard.press("Space");
  if (await page.evaluate(()=>window.isolatedClicks())) throw Error("keyboard activated background opener");
  await page.evaluate(() => {
    window.isolatedFirst.close();
    const opener=window.isolatedOpener;
    if (opener.style.getPropertyValue("pointer-events")!=="none") throw Error("shared opener released early");
    window.isolatedSecond.close();
    if (opener.style.getPropertyValue("pointer-events")!=="auto" || opener.style.getPropertyPriority("pointer-events")!=="important") throw Error("shared opener original style not restored");
    opener.remove(); window.isolatedRoots.forEach(root=>root.remove());
    const root=document.createElement("div"), background=document.createElement("button");
    document.body.append(root,background); document.activeElement.blur();
    if (document.activeElement!==document.body) throw Error("expected body focus");
    const scope=window.openModalScope({surface:root,onOpenAutoFocus:e=>e.preventDefault()});
    if (!background.closest("[inert]")) throw Error("body opener disabled background isolation");
    scope.close(); root.remove(); background.remove();
  });
  for (const tag of ["input", "textarea", "editable"]) {
    await page.evaluate(tag => {
      const node=document.createElement(tag === "editable" ? "div" : tag);
      if (tag === "editable") { node.contentEditable="true"; node.textContent="original"; }
      else node.value="original";
      const surface=document.createElement("div"), target=document.createElement("button"); target.textContent="Modal target"; surface.append(target);
      document.body.append(node,surface); node.focus();
      const scope=window.openModalScope({surface,onOpenAutoFocus:e=>e.preventDefault()});
      Object.assign(window,{editNode:node,editSurface:surface,editScope:scope});
    },tag);
    await page.keyboard.type("xyz"); await page.keyboard.press("Backspace"); await page.keyboard.press("Delete");
    await page.evaluate(() => {
      const node=window.editNode;
      const paste=new ClipboardEvent("paste",{bubbles:true,cancelable:true});
      const before=new InputEvent("beforeinput",{bubbles:true,cancelable:true,inputType:"insertFromPaste",data:"pasted"});
      if (node.dispatchEvent(paste) || node.dispatchEvent(before)) throw Error("paste not blocked");
      const text=node.isContentEditable ? node.textContent : node.value;
      if(text!=="original") throw Error("background editor changed");
    });
    await page.keyboard.press("Tab");
    if (!(await page.getByRole("button",{name:"Modal target"}).evaluate(e=>e===document.activeElement))) throw Error("Tab did not enter modal from editor");
    await page.evaluate(()=>{window.editScope.close(); window.editSurface.remove();});
    await page.keyboard.type("z");
    await page.evaluate(()=>{
      const node=window.editNode, text=node.isContentEditable ? node.textContent : node.value;
      if(!text.includes("z")) throw Error("editor not restored after close");
      node.remove();
    });
  }
  const opener = page.getByRole("button", {name:"Open parent"});
  await opener.click();
  const first = page.getByRole("button", {name:"First Parent"});
  await first.waitFor();
  if (!(await first.evaluate(e => e === document.activeElement))) throw Error("Initial focus failed");
  if (await page.locator("body").evaluate(e => e.style.overflow) !== "hidden") throw Error("Scroll was not locked");
  if (!(await page.locator("#root").evaluate(e => e.hasAttribute("inert")))) throw Error("Background was not inert");
  const last = page.getByRole("button", {name:"Open child"});
  await last.focus(); await page.keyboard.press("Tab");
  if (!(await first.evaluate(e => e === document.activeElement))) throw Error("Tab did not wrap");
  await page.keyboard.press("Shift+Tab");
  if (!(await last.evaluate(e => e === document.activeElement))) throw Error("Shift+Tab did not wrap");
  await page.locator("#root").evaluate(e => e.removeAttribute("inert"));
  await page.locator("#root button").first().evaluate(e => e.focus());
  if (!(await last.evaluate(e => e === document.activeElement))) throw Error("Programmatic focus escaped");
  await page.locator("#root").evaluate(e => e.setAttribute("inert", ""));
  await last.click();
  const child = page.getByRole("dialog", {name:"Child"}); await child.waitFor();
  if (!(await page.getByRole("button", {name:"First Child"}).evaluate(e => e === document.activeElement))) throw Error("Child focus failed");
  await page.getByRole("button", {name:"Add branch Child"}).click();
  const branch = page.getByRole("button", {name:"Portal action"}); await branch.focus();
  if (!(await branch.evaluate(e => e === document.activeElement))) throw Error("Portal branch focus failed");
  await page.getByRole("button", {name:"Remove branch Child"}).evaluate(e => e.click());
  await branch.waitFor({state:"detached"});
  if (!(await child.evaluate(e => e.contains(document.activeElement)))) throw Error("Focus escaped after branch removal");
  await page.getByRole("button", {name:"Close Child"}).click();
  await child.waitFor({state:"detached"});
  if (!(await last.evaluate(e => e === document.activeElement))) throw Error("Child opener was not restored");
  if (await page.locator("body").evaluate(e => e.style.overflow) !== "hidden") throw Error("Scroll lock released too early");
  await page.getByRole("button", {name:"Close Parent"}).click();
  if (!(await opener.evaluate(e => e === document.activeElement))) throw Error("Parent opener was not restored");
  const restored = await page.evaluate(() => ({overflow:document.body.style.getPropertyValue("overflow"),priority:document.body.style.getPropertyPriority("overflow"),inert:document.getElementById("existing").getAttribute("inert"),aria:document.getElementById("existing").getAttribute("aria-hidden"),root:document.getElementById("root").hasAttribute("inert")}));
  if (JSON.stringify(restored) !== JSON.stringify({overflow:"scroll",priority:"important",inert:"existing",aria:"false",root:false})) throw Error("Original background or scroll state was not restored");
  await page.getByRole("button", {name:"Open without autofocus"}).click();
  await page.getByRole("dialog", {name:"Parent"}).waitFor();
  if (await page.getByRole("button", {name:"First Parent"}).evaluate(e => e === document.activeElement)) throw Error("Cancelled initial focus ran");
  await page.getByRole("button", {name:"Close Parent"}).click();
  await page.getByRole("button", {name:"Open without restore"}).click();
  await page.getByRole("button", {name:"Close Parent"}).click();
  if (await page.getByRole("button", {name:"Open without restore"}).evaluate(e => e === document.activeElement)) throw Error("Cancelled restore ran");
  await page.evaluate(() => {
    const parent=document.createElement("div"), child=document.createElement("div");
    document.body.append(parent,child);
    const a=window.openModalScope({surface:parent}), b=window.openModalScope({surface:child});
    if (document.activeElement !== child || child.getAttribute("tabindex") !== "-1") throw Error("Empty surface was not focusable");
    a.close(); a.close();
    if (document.body.style.overflow !== "hidden") throw Error("Out-of-order close released scroll lock");
    b.close(); b.close();
    if (child.hasAttribute("tabindex") || document.body.style.getPropertyValue("overflow") !== "scroll") throw Error("Out-of-order cleanup failed");
    let failed = false;
    try { window.openModalScope({surface:parent,onOpenAutoFocus:()=>{throw Error("expected")}}); } catch { failed = true; }
    if (!failed || document.body.style.getPropertyValue("overflow") !== "scroll" || document.getElementById("root").hasAttribute("inert")) throw Error("Failed open leaked modal state");
    parent.remove(); child.remove();
    const oldSurface=document.createElement("div"), nextSurface=document.createElement("div");
    oldSurface.innerHTML="<button>Old modal</button>"; nextSurface.innerHTML="<button>New modal</button>";
    document.body.append(oldSurface,nextSurface);
    let next;
    const old=window.openModalScope({surface:oldSurface,onCloseAutoFocus:()=>{next=window.openModalScope({surface:nextSurface})}});
    old.close();
    if (document.activeElement?.textContent !== "New modal") throw Error("Closing modal stole newly opened modal focus");
    next.close(); oldSurface.remove(); nextSurface.remove();
    const ordered=document.createElement("div");
    ordered.innerHTML="<button tabindex=2>Second positive</button><button tabindex=1>First positive</button><input type=radio name=group><input type=radio name=group checked>";
    document.body.append(ordered);
    window.orderedScope=window.openModalScope({surface:ordered});
  });
  const orderedFirst = page.getByRole("button", {name:"First positive"});
  if (!(await orderedFirst.evaluate(e => e === document.activeElement))) throw Error("Positive tabindex order failed");
  await page.keyboard.press("Shift+Tab");
  if (!(await page.locator("input[type=radio]:checked").evaluate(e => e === document.activeElement))) throw Error("Radio group reverse wrap failed");
  await page.evaluate(() => { window.orderedScope.close(); document.querySelector("button[tabindex=\"2\"]").parentElement.remove(); });
  await page.evaluate(async () => {
    const opener=document.querySelector("#root button"); opener.focus();
    const parent=document.createElement("div"), child=document.createElement("div");
    parent.innerHTML="<button>Child opener</button>"; child.innerHTML="<button>Child focus</button>";
    document.body.append(parent,child);
    const a=window.openModalScope({surface:parent});
    parent.querySelector("button").focus();
    const b=window.openModalScope({surface:child});
    a.close(); parent.remove(); b.close();
    if (document.activeElement !== opener) throw Error("Out-of-order close lost outer opener");
    child.remove();
    const surface=document.createElement("div");
    surface.innerHTML="<button>Removed focus</button><button>Surviving focus</button>";
    document.body.append(surface);
    const scope=window.openModalScope({surface});
    surface.querySelector("button").remove();
    await Promise.resolve();
    if (document.activeElement?.textContent !== "Surviving focus") throw Error("Removed focus was not recovered");
    scope.close(); surface.remove();
    const reordered=document.createElement("div");
    reordered.innerHTML="<button>Reordered focus</button><button>Other focus</button>";
    document.body.append(reordered);
    const reorderScope=window.openModalScope({surface:reordered});
    const original=reordered.querySelector("button");
    reordered.append(original);
    await Promise.resolve();
    if (document.activeElement !== original) throw Error("Reordered focus was not restored");
    reordered.append(original);
    reordered.querySelector("button").focus();
    await Promise.resolve();
    if (document.activeElement?.textContent !== "Other focus") throw Error("Reorder overwrote intentional focus");
    reorderScope.close(); reordered.remove();
    const style=document.body.style;
    style.removeProperty("overflow");
    style.setProperty("overflow-x", "clip", "important");
    style.setProperty("overflow-y", "scroll");
    const overlay=document.createElement("div"); document.body.append(overlay);
    const locked=window.openModalScope({surface:overlay}); locked.close(); overlay.remove();
    if (style.getPropertyValue("overflow-x") !== "clip" || style.getPropertyPriority("overflow-x") !== "important" || style.getPropertyValue("overflow-y") !== "scroll" || style.getPropertyPriority("overflow-y") !== "") throw Error("Mixed axis overflow was not restored");
  });
}'
