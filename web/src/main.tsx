import "@fontsource-variable/geist";
import "@fontsource-variable/geist-mono";
import "@xyflow/react/dist/style.css";
import "./styles.css";
import "./nodes.css";
import { StrictMode } from "react";
import { createRoot } from "react-dom/client";
import { Canvas } from "./Canvas";
import { language } from "./i18n";
import { trackVisualViewport } from "./viewport";

const root = document.getElementById("root");
if (!root) throw new Error("missing #root element");
document.documentElement.lang = language;
trackVisualViewport();
createRoot(root).render(
  <StrictMode>
    <Canvas />
  </StrictMode>,
);
