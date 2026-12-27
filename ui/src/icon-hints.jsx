import { useEffect } from "react";
import { installIconHints } from "./install-icon-hints.js";

export function IconHints() {
  useEffect(installIconHints, []);
  return null;
}
