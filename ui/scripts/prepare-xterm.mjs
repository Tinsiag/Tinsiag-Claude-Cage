import { mkdirSync, readFileSync, writeFileSync } from "node:fs";

const packageRoot = new URL("../node_modules/@xterm/xterm/", import.meta.url);
const manifest = JSON.parse(readFileSync(new URL("package.json", packageRoot), "utf8"));
let source = readFileSync(new URL(manifest.module, packageRoot), "utf8");

function patch(original, replacement) {
  if (manifest.version !== "6.0.0" || source.split(original).length !== 2) {
    throw new Error("Review the xterm IME patches when updating @xterm/xterm");
  }
  source = source.replace(original, replacement);
}

// xtermjs/xterm.js#6200: a modifier alone must preserve the input deduplication gate.
patch("_keyDown(e){if(this._keyDownHandled=!1,this._keyDownSeen=!0,", `_keyDown(e){
  this._keyDownHandled = false;
  if (![16, 17, 18, 91, 92, 93, 224].includes(e.keyCode) && e.key !== "Meta") {
    this._keyDownSeen = true;
  }
  if (`);

// #2042: the committed candidate can be longer than the preedit. Send it
// before the next key, even when WebKit updates the textarea after compositionend.
// Keep xterm's textarea path for commits without a compositionstart.
patch('this.textarea,"compositionend",()=>this._compositionHelper.compositionend()',
      'this.textarea,"compositionend",e=>this._compositionHelper.compositionend(e)');
patch("compositionend(){this._finalizeComposition(!0)}", `compositionend(event){
  if (!this._isComposing || typeof event?.data !== "string") return this._finalizeComposition(true);
  this._compositionView.classList.remove("active");
  this._isComposing = false;
  if (event.data) this._coreService.triggerDataEvent(event.data, true);
}`);

// A 229 key can enter punctuation directly or start another composition.
// Finish its textarea diff before the next input owns or clears the textarea.
// A stale timer after Enter would interpret the clear as a Backspace.
patch("compositionstart(){this._isComposing=!0,", "compositionstart(){this._flushDirect?.();this._isComposing=!0,");
patch("keydown(t){if(this._isComposing||this._isSendingComposition)",
      "keydown(t){if(![16,17,18,20].includes(t.keyCode))this._flushDirect?.();if(this._isComposing||this._isSendingComposition)");
patch("_handleAnyTextareaChanges(){let t=this._textarea.value;setTimeout(()=>{", `_handleAnyTextareaChanges(){
  let t = this._textarea.value;
  const flush = this._flushDirect = () => {
    if (this._flushDirect !== flush) return;
    this._flushDirect = undefined;
`);
patch("}},0)}updateCompositionElements(t){", "}};setTimeout(flush,0)}updateCompositionElements(t){");

const generated = new URL("../.generated/", import.meta.url);
mkdirSync(generated, { recursive: true });
writeFileSync(new URL("xterm.mjs", generated), source.replace("//# sourceMappingURL=xterm.mjs.map", ""));
