import { mobileText } from "./language.mjs";
import React, { useCallback, useEffect, useRef, useState } from "react";
import { Camera, FileText, Images, LoaderCircle, Plus, X } from "lucide-react";
import { attachmentLimit, sizeLabel } from "./attachments.mjs";
import { prepareAttachment, preparePhoto } from "./session-photos.mjs";
import { Sheet } from "./steps";

// What will go with the next message. Files are read and cleaned as soon as
// they are chosen and uploaded when the message is sent.
export function useAttachments({ files, upload }) {
  const [items, setItems] = useState([]);
  const [uploading, setUploading] = useState(null);
  const controller = useRef(null), alive = useRef(true), known = useRef(items);
  known.current = items;
  useEffect(() => {
    alive.current = true;
    return () => { alive.current = false; controller.current?.abort(); known.current.forEach(item => item.url && URL.revokeObjectURL(item.url)); };
  }, []);
  const add = useCallback(list => {
    // One at a time: a decoded photo takes tens of megabytes.
    let previous = Promise.resolve();
    const chosen = [...list].filter(file => files || file.type.startsWith("image/")).slice(0, attachmentLimit).map(file => {
      const ready = previous.then(async () => files ? prepareAttachment(file) : { kind: "image", bytes: await preparePhoto(file) });
      previous = ready.catch(() => {}); // Reported when it is sent.
      return { id: crypto.randomUUID(), ready, name: file.name, size: file.size, url: file.type.startsWith("image/") ? URL.createObjectURL(file) : "" };
    });
    setItems(old => [...old, ...chosen].slice(0, attachmentLimit));
  }, [files]);
  const remove = useCallback(item => { if (item.url) URL.revokeObjectURL(item.url); setItems(old => old.filter(other => other !== item)); }, []);
  // Resolves to what was stored, or to null when it was stopped. A failed
  // upload keeps the items; those already stored are not sent again.
  const send = useCallback(async () => {
    const list = known.current, stored = [], own = controller.current = new AbortController();
    try {
      for (const [index, item] of list.entries()) {
        const show = ratio => alive.current && setUploading(Math.round((index + ratio) / list.length * 100));
        show(0);
        const prepared = await item.ready;
        item.path ||= await upload(prepared, { signal: own.signal, onProgress: show });
        stored.push({ kind: prepared.kind, path: item.path });
      }
      return alive.current ? stored : null;
    } catch (error) {
      if (own.signal.aborted || !alive.current) return null;
      throw error;
    } finally { if (alive.current) setUploading(null); }
  }, [upload]);
  const clear = useCallback(() => { known.current.forEach(item => item.url && URL.revokeObjectURL(item.url)); setItems([]); }, []);
  const cancel = useCallback(() => controller.current?.abort(), []);
  return { items, uploading, files, add, remove, send, clear, cancel };
}

export function AttachmentTray({ attachments }) {
  const { items, uploading, remove, cancel } = attachments;
  const [undrawn, setUndrawn] = useState({});
  if (!items.length) return null;
  return <ul className="photo-tray" aria-label={mobileText("待发送的附件")}>
    {uploading !== null && <li className="photo-progress" role="status"><LoaderCircle size={15} className="spin" />{mobileText("正在上传 {0}%", uploading)}
      <button type="button" onClick={cancel}>{mobileText("取消")}</button></li>}
    {items.map((item, index) => <li key={item.id}>
      {item.url && !undrawn[item.id] ? <img src={item.url} alt={mobileText("附件 {0} / {1}", index + 1, items.length)} onError={() => setUndrawn(old => ({ ...old, [item.id]: true }))} />
        : <div className="file-tile"><FileText size={18} /><strong>{item.name}</strong><small>{sizeLabel(item.size)}</small></div>}
      {uploading === null && <button type="button" aria-label={mobileText("移除附件")} onClick={() => remove(item)}><X size={14} /></button>}</li>)}
  </ul>;
}

// The button, its choices and the pickers behind them.
export function AttachmentButton({ attachments, disabled, open, onOpen, onClose, children }) {
  const album = useRef(null), camera = useRef(null), document = useRef(null);
  const { files, add, items, uploading } = attachments;
  const label = files ? mobileText("添加图片或文件") : mobileText("添加图片");
  const take = event => { add(event.target.files || []); event.target.value = ""; };
  const choose = input => () => { input.current.click(); onClose(); };
  return <>
    <button type="button" className="composer-action plain" aria-label={label} title={label} disabled={disabled || uploading !== null || items.length >= attachmentLimit} onClick={onOpen}><Plus size={22} /></button>
    <input ref={album} type="file" accept="image/*" multiple hidden onChange={take} />
    <input ref={camera} type="file" accept="image/*" capture="environment" hidden onChange={take} />
    {files && <input ref={document} type="file" multiple hidden data-kind="file" onChange={take} />}
    {open && <Sheet title={label} onClose={onClose}>
      <div className={files ? "attach-choices three" : "attach-choices"}>
        <button type="button" onClick={choose(camera)}><Camera size={24} />{mobileText("拍照")}</button>
        <button type="button" onClick={choose(album)}><Images size={24} />{mobileText("从相册选择")}</button>
        {files && <button type="button" onClick={choose(document)}><FileText size={24} />{mobileText("选择文件")}</button>}
      </div>
      <p className="note">{mobileText("定位、拍摄时间、设备型号、作者等附带信息会先清除，清不干净的文件不会发送。图片和文件本身的内容不会改动。")}</p>
      {children}
    </Sheet>}
  </>;
}
