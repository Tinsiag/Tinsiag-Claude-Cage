import { useEffect, useRef, useState } from "react";

// Keeps the newest message in view until the reader scrolls up.
export function useTranscriptScroll(content) {
  const box = useRef(null), follow = useRef(true), scrolled = useRef(0);
  const [behind, setBehind] = useState(false);
  const stay = () => { if (follow.current && box.current) box.current.scrollTop = box.current.scrollHeight; };
  useEffect(stay, content);
  useEffect(() => {
    // The composer grows with pictures, approvals and longer drafts.
    const element = box.current;
    const observer = new ResizeObserver(stay);
    observer.observe(element);
    element.addEventListener("load", stay, true); // Pictures take their height late.
    return () => { observer.disconnect(); element.removeEventListener("load", stay, true); };
  }, []);
  const onScroll = () => {
    // New content also leaves the end out of view. Only moving up stops following.
    const element = box.current, up = element.scrollTop < scrolled.current;
    scrolled.current = element.scrollTop;
    if (element.scrollHeight - element.scrollTop - element.clientHeight < 64) follow.current = true;
    else if (up) follow.current = false;
    setBehind(!follow.current);
  };
  const jump = () => { follow.current = true; setBehind(false); box.current?.scrollTo({ top: box.current.scrollHeight, behavior: "smooth" }); };
  return { box, follow, behind, onScroll, jump };
}
