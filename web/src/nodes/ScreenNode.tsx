import { useEffect, useState } from "react";
import type { NodeData } from "../graph";
import { text } from "../i18n";

export function ScreenFace({ data }: { data: NodeData }) {
  const machine = data.screen?.supported && !data.offline ? data.screen.machine : undefined;
  const [image, setImage] = useState<string>();
  useEffect(() => {
    if (!machine) return;
    let stopped = false;
    let url: string | undefined;
    let socket: WebSocket;
    let retry: ReturnType<typeof setTimeout>;
    const clear = () => { if (url) URL.revokeObjectURL(url); url = undefined; setImage(undefined); };
    const connect = () => {
      const endpoint = new URL(`/api/v1/m/${encodeURIComponent(machine)}/screen/ws`, location.href);
      endpoint.protocol = location.protocol === "https:" ? "wss:" : "ws:";
      socket = new WebSocket(endpoint);
      socket.binaryType = "blob";
      socket.onmessage = (event: MessageEvent<unknown>) => {
        if (stopped || !(event.data instanceof Blob)) return;
        if (url) URL.revokeObjectURL(url);
        url = URL.createObjectURL(new Blob([event.data], { type: "image/jpeg" }));
        setImage(url);
      };
      socket.onclose = () => { if (!stopped) { clear(); retry = setTimeout(connect, 2000); } };
    };
    connect();
    return () => { stopped = true; clearTimeout(retry); socket.close(); clear(); };
  }, [machine]);
  return <div className="screen-display nodrag nowheel" onKeyDown={(e) => e.stopPropagation()}>
    {machine && image ? <img src={image} alt={text.screenView} draggable={false} /> : <p role="status">{data.screen?.supported === false ? text.screenUnsupported : text.noSignal}</p>}
    <span className="sub">{text.resizeScreen}</span>
  </div>;
}
