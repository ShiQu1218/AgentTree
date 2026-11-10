import "@xyflow/react/dist/style.css";
import "./styles.css";
import { StrictMode } from "react";
import { createRoot } from "react-dom/client";
import { Canvas } from "./Canvas";

const root = document.getElementById("root");
if (!root) throw new Error("missing #root element");
document.documentElement.lang = navigator.language;
createRoot(root).render(
  <StrictMode>
    <Canvas />
  </StrictMode>,
);
