import {
  useEffect,
  useRef,
  useState,
  type ClipboardEvent,
  type CompositionEvent,
  type FocusEvent,
  type FormEvent,
  type KeyboardEvent,
  type PointerEvent,
  type WheelEvent,
} from "react";
import type { NodeData } from "../graph";
import { text } from "../i18n";
import { HardwareVideo, validVideoProfile, type VideoProfile } from "./HardwareVideo";
import { DirectVideo } from "./DirectVideo";
import { Fields } from "./Fields";
import {
  chordMessages,
  computeCursorOverlayRect,
  computeRenderedImageRect,
  createFrameDecoderQueue,
  CursorShapeStore,
  cursorCss,
  HEARTBEAT_INTERVAL_MS,
  isAllowedKeyCode,
  loadDisplayChoice,
  isPointerButton,
  remoteButton,
  mapPointerToFrame,
  normalizeWheelDelta,
  parseControlMessage,
  PROTOCOL_VERSION,
  RemoteInputSession,
  SPECIAL_KEY_CHORDS,
  resolveDisplay,
  saveDisplayChoice,
  validateClipboardText,
  validateTextInput,
  type ControlClientMessage,
  type ControlState,
  type DisplayInfo,
  type FrameSize,
  type ScaleMode,
} from "../screen";

// Slightly longer than the host's 3s resend interval, so the hint stays up while input stays blocked.
const INPUT_BLOCKED_HINT_MS = 5000;

const specialKeyLabels: Record<string, string> = {
  win: text.screenKeyWin,
  altTab: text.screenKeyAltTab,
  ctrlEsc: text.screenKeyCtrlEsc,
  ctrlShiftEsc: text.screenKeyCtrlShiftEsc,
  altF4: text.screenKeyAltF4,
  printScreen: text.screenKeyPrintScreen,
};

// Back/forward buttons would otherwise navigate the browser away from the remote screen.
const preventBrowserNavButtons = (e: { button: number; preventDefault(): void }) => {
  if (e.button === 3 || e.button === 4) e.preventDefault();
};

export function ScreenFace({ data }: { data: NodeData }) {
  return <>
    <Fields data={data} />
    {data.node.fields.enabled !== false ? <ScreenSession data={data} /> : <p role="status">{text.screenViewOff}</p>}
  </>;
}

function ScreenSession({ data }: { data: NodeData }) {
  const supported = data.screen?.supported;
  const machine = supported && !data.offline ? data.screen?.machine : undefined;
  const isRemoteDesktop = Boolean(machine && data.screen?.remoteDesktop === 1);

  const [image, setImage] = useState<string>();
  const [hardware,setHardware]=useState(false);
  const [videoDraft,setVideoDraft]=useState<VideoProfile>({width:1920,height:1080,fps:60});
  const [videoProfile,setVideoProfile]=useState(videoDraft);
  const [videoGeneration,setVideoGeneration]=useState(0);
  const videoRef=useRef<HTMLVideoElement>(null);
  const canvasRef=useRef<HTMLCanvasElement>(null);
  const directAvailable=typeof VideoDecoder!=="undefined"&&window.isSecureContext;
  const [lowLatency,setLowLatency]=useState(directAvailable);
  const [frameSize, setFrameSize] = useState<FrameSize | null>(null);
  const [displays, setDisplays] = useState<DisplayInfo[]>([]);
  const [display, setDisplay] = useState(() => (machine ? loadDisplayChoice(machine) : 0));
  const [scaleMode, setScaleMode] = useState<ScaleMode>("fit");
  const [isFullscreen, setIsFullscreen] = useState(false);

  const [controlAllowed, setControlAllowed] = useState(false);
  const [clipboardAllowed, setClipboardAllowed] = useState(false);
  const [controlState, setControlState] = useState<ControlState>("readonly");
  const [clipboardEnabled, setClipboardEnabled] = useState(false);
  const [showClipboardPanel, setShowClipboardPanel] = useState(false);
  const [clipboardDraft, setClipboardDraft] = useState("");
  const [clipboardNotice, setClipboardNotice] = useState<string>();
  const [statusError, setStatusError] = useState<string>();
  const inputBlockedTimerRef = useRef<number | undefined>(undefined);
  useEffect(() => () => window.clearTimeout(inputBlockedTimerRef.current), []);
  const [protocolError, setProtocolError] = useState<string>();

  const faceRef = useRef<HTMLDivElement>(null);
  const displayRef = useRef<HTMLDivElement>(null);
  const imageRef = useRef<HTMLImageElement>(null);
  const imeInputRef = useRef<HTMLTextAreaElement>(null);
  const manualClipboardRef = useRef<HTMLTextAreaElement>(null);

  const controlSocketRef = useRef<WebSocket | null>(null);
  const sessionRef = useRef(new RemoteInputSession());
  const frameRef = useRef<FrameSize | null>(null);
  const controlStateRef = useRef<ControlState>("readonly");
  const cursorOverlayRef = useRef<HTMLImageElement>(null);
  const cursorShapesRef = useRef(new CursorShapeStore());
  const remoteCursorRef = useRef<{ id: number; x: number; y: number; visible: boolean } | null>(null);
  const pointerOverRef = useRef(false);
  // Touch starts in pan mode, so a swipe moves the canvas instead of clicking the remote computer.
  const [touchControl, setTouchControl] = useState(false);
  const touchControlRef = useRef(false);
  touchControlRef.current = touchControl;
  // A phone has no right button: the next tap is a right-click while this is on.
  const [touchRight, setTouchRight] = useState(false);
  const touchRightRef = useRef(false);
  touchRightRef.current = touchRight;
  const applyCursorRef = useRef<() => void>(() => {});
  const controlAllowedRef = useRef(false);
  const clipboardAllowedRef = useRef(false);
  const clipboardEnabledRef = useRef(false);
  const clipboardEpochRef = useRef(0);
  const protocolErrorRef = useRef<string | undefined>(undefined);

  const queuedMoveRef = useRef<ControlClientMessage | null>(null);
  const moveRafRef = useRef<number | null>(null);
  const composingRef = useRef(false);
  const justComposedRef = useRef(false);
  const handledKeyDownRef = useRef(false);

  const sendControl = (msg: ControlClientMessage): boolean => {
    const ws = controlSocketRef.current;
    if (!ws || ws.readyState !== WebSocket.OPEN) return false;
    ws.send(JSON.stringify(msg));
    return true;
  };

  const cancelQueuedMove = () => {
    queuedMoveRef.current = null;
    if (moveRafRef.current !== null) {
      cancelAnimationFrame(moveRafRef.current);
      moveRafRef.current = null;
    }
  };

  const flushQueuedMove = () => {
    if (moveRafRef.current !== null) {
      cancelAnimationFrame(moveRafRef.current);
      moveRafRef.current = null;
    }
    const move = queuedMoveRef.current;
    queuedMoveRef.current = null;
    if (move && controlStateRef.current === "granted") {
      sendControl(move);
    }
  };

  const sendHeldRelease = () => {
    clipboardEpochRef.current++;
    sessionRef.current.cancelPendingPaste();
    cancelQueuedMove();
    const drained = sessionRef.current.drainHeldInputs(frameRef.current);
    if (controlStateRef.current === "granted") {
      for (const msg of drained) {
        sendControl(msg);
      }
    }
  };

  const resetControlToReadOnly = (nextState: ControlState = "readonly") => {
    clipboardEpochRef.current++;
    cancelQueuedMove();
    sessionRef.current.resetAll();
    controlStateRef.current = nextState;
    setControlState(nextState);
    clipboardEnabledRef.current = false;
    setClipboardEnabled(false);
  };

  const releaseControl = () => {
    const wasActive = controlStateRef.current === "granted" || controlStateRef.current === "acquiring";
    sendHeldRelease();
    if (wasActive) {
      sendControl({ type: "release" });
    }
    resetControlToReadOnly("readonly");
  };

  // While controlling and hovering, the browser draws the remote cursor itself (no network delay). Otherwise an
  // overlay image shows it at the position the host reports.
  const applyCursor = () => {
    const display = displayRef.current;
    if (!display) return;
    const cur = remoteCursorRef.current;
    const shape = cur && cur.id ? cursorShapesRef.current.get(cur.id) : undefined;
    const local = controlStateRef.current === "granted" && pointerOverRef.current;
    // No cursor data at all means an older host that still paints the cursor into the video.
    display.style.cursor = !local ? "" : !cur || !cur.visible ? "none" : shape ? cursorCss(shape) : "default";

    const overlay = cursorOverlayRef.current;
    if (!overlay) return;
    const media = hardware ? (lowLatency ? canvasRef.current : videoRef.current) : imageRef.current;
    const frame = frameRef.current;
    let rect = null;
    if (!local && cur?.visible && shape && media && frame) {
      const rendered = computeRenderedImageRect(media.getBoundingClientRect(), frame, scaleMode);
      const box = display.getBoundingClientRect();
      // Canvas zoom scales the node with a CSS transform; the overlay lives in untransformed layout pixels.
      const zoom = display.offsetWidth > 0 ? box.width / display.offsetWidth : 1;
      if (rendered && zoom > 0) {
        rect = computeCursorOverlayRect(
          {
            left: (rendered.left - box.left) / zoom - display.clientLeft + display.scrollLeft,
            top: (rendered.top - box.top) / zoom - display.clientTop + display.scrollTop,
            width: rendered.width / zoom,
            height: rendered.height / zoom,
          },
          frame,
          cur,
          shape,
        );
      }
    }
    if (!rect || !shape) {
      overlay.style.display = "none";
      return;
    }
    if (overlay.dataset.shape !== String(shape.id)) {
      overlay.src = `data:image/png;base64,${shape.png}`;
      overlay.dataset.shape = String(shape.id);
    }
    overlay.style.display = "block";
    overlay.style.left = `${rect.left}px`;
    overlay.style.top = `${rect.top}px`;
    overlay.style.width = `${rect.width}px`;
    overlay.style.height = `${rect.height}px`;
  };
  applyCursorRef.current = applyCursor;

  useEffect(() => {
    applyCursorRef.current();
  }, [controlState, scaleMode, frameSize, hardware, lowLatency, image]);

  useEffect(() => {
    const display = displayRef.current;
    if (!display || typeof ResizeObserver === "undefined") return;
    // Deferred a frame so overlay writes never land inside the observer callback (avoids loop warnings).
    let frameId = 0;
    const observer = new ResizeObserver(() => {
      cancelAnimationFrame(frameId);
      frameId = requestAnimationFrame(() => applyCursorRef.current());
    });
    observer.observe(display);
    return () => {
      cancelAnimationFrame(frameId);
      observer.disconnect();
    };
  }, []);

  const focusInteractiveSurface = () => {
    imeInputRef.current?.focus({ preventScroll: true });
  };

  useEffect(() => {
    if (machine) setDisplay(loadDisplayChoice(machine));
  }, [machine]);

  useEffect(() => {
    const onFullscreenChange = () => {
      setIsFullscreen(Boolean(faceRef.current && document.fullscreenElement === faceRef.current));
    };
    document.addEventListener("fullscreenchange", onFullscreenChange);
    return () => document.removeEventListener("fullscreenchange", onFullscreenChange);
  }, []);

  // Keyboard Lock (Chromium only) delivers Win, Alt+Tab, Esc, Ctrl+W etc. to the page while fullscreen and controlling.
  useEffect(() => {
    const keyboard = (navigator as Navigator & { keyboard?: { lock?: () => Promise<void>; unlock?: () => void } }).keyboard;
    if (!keyboard?.lock || !isFullscreen || controlState !== "granted") return;
    void keyboard.lock().catch(() => {});
    return () => keyboard.unlock?.();
  }, [isFullscreen, controlState]);

  // Legacy read-only connection when remoteDesktop: 1 is not offered.
  useEffect(() => {
    if (!machine || isRemoteDesktop) return;
    let stopped = false;
    let url: string | undefined;
    let socket: WebSocket | undefined;
    let retry: ReturnType<typeof setTimeout> | undefined;
    const clear = () => {
      if (url) URL.revokeObjectURL(url);
      url = undefined;
      setImage(undefined);
      frameRef.current = null;
      setFrameSize(null);
    };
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
      socket.onclose = () => {
        if (!stopped) {
          clear();
          retry = setTimeout(connect, 2000);
        }
      };
    };
    connect();
    return () => {
      stopped = true;
      clearTimeout(retry);
      if (socket) {
        socket.onclose = null;
        socket.close();
      }
      clear();
    };
  }, [machine, isRemoteDesktop]);

  // New Remote Desktop stream + control sockets when remoteDesktop === 1.
  useEffect(() => {
    if (!machine || !isRemoteDesktop) {
      setControlAllowed(false);
      setClipboardAllowed(false);
      controlAllowedRef.current = false;
      clipboardAllowedRef.current = false;
      protocolErrorRef.current = undefined;
      setProtocolError(undefined);
      setStatusError(undefined);
      setDisplays([]);
      resetControlToReadOnly("readonly");
      return;
    }

    let stopped = false;
    let streamSocket: WebSocket | undefined;
    let controlSocket: WebSocket | undefined;
    let streamRetry: ReturnType<typeof setTimeout> | undefined;
    let controlRetry: ReturnType<typeof setTimeout> | undefined;
    let heartbeatTimer: ReturnType<typeof setInterval> | undefined;
    let decoderQueue: ReturnType<typeof createFrameDecoderQueue> | undefined;

    const stopHeartbeat = () => {
      if (heartbeatTimer !== undefined) {
        clearInterval(heartbeatTimer);
        heartbeatTimer = undefined;
      }
    };

    const startHeartbeat = () => {
      stopHeartbeat();
      heartbeatTimer = setInterval(() => {
        if (controlStateRef.current === "granted") {
          sendControl({ type: "heartbeat" });
        }
      }, HEARTBEAT_INTERVAL_MS);
    };

    const handleUnsupportedVersion = () => {
      protocolErrorRef.current = text.screenProtocolUnsupported;
      setProtocolError(text.screenProtocolUnsupported);
      stopHeartbeat();
      sendHeldRelease();
      sendControl({ type: "release" });
      controlAllowedRef.current = false;
      clipboardAllowedRef.current = false;
      setControlAllowed(false);
      setClipboardAllowed(false);
      resetControlToReadOnly("readonly");
    };

    const connectStream = () => {
      decoderQueue?.dispose();
      decoderQueue = createFrameDecoderQueue({
        onFrameReady: ({ url, width, height, sizeChanged }) => {
          if (stopped) return;
          frameRef.current = { width, height };
          if (sizeChanged) {
            sendHeldRelease();
          }
          setFrameSize({ width, height });
          setImage(url);
        },
        onUnsupportedVersion: handleUnsupportedVersion,
        onError: (_code, message) => {
          if (!stopped && message) setStatusError(message);
        },
      });

      const endpoint = new URL(`/api/v1/m/${encodeURIComponent(machine)}/screen/stream/ws`, location.href);
      endpoint.protocol = location.protocol === "https:" ? "wss:" : "ws:";
      if (display) endpoint.searchParams.set("display", String(display));
      streamSocket = new WebSocket(endpoint);
      streamSocket.binaryType = "blob";
      streamSocket.onmessage = (event: MessageEvent<unknown>) => {
        if (stopped || !decoderQueue) return;
        if (typeof event.data === "string") {
          decoderQueue.handleText(event.data);
        } else {
          decoderQueue.handleBinary(event.data);
        }
      };
      streamSocket.onclose = () => {
        if (stopped) return;
        stopHeartbeat();
        releaseControl();
        decoderQueue?.dispose();
        decoderQueue = undefined;
        frameRef.current = null;
        setFrameSize(null);
        setImage(undefined);
        streamRetry = setTimeout(connectStream, 2000);
      };
    };

    const resetRemoteCursor = () => {
      remoteCursorRef.current = null;
      cursorShapesRef.current.clear();
      const overlay = cursorOverlayRef.current;
      if (overlay) delete overlay.dataset.shape;
      applyCursorRef.current();
    };

    const connectControl = () => {
      const endpoint = new URL(`/api/v1/m/${encodeURIComponent(machine)}/screen/control/ws`, location.href);
      endpoint.protocol = location.protocol === "https:" ? "wss:" : "ws:";
      controlSocket = new WebSocket(endpoint);
      controlSocketRef.current = controlSocket;
      resetRemoteCursor();

      controlSocket.onmessage = (event: MessageEvent<unknown>) => {
        if (stopped || typeof event.data !== "string") return;
        const msg = parseControlMessage(event.data);
        if (!msg) return;

        switch (msg.type) {
          case "cursor-shape":
            cursorShapesRef.current.add(msg);
            applyCursorRef.current();
            break;
          case "cursor":
            remoteCursorRef.current = { id: msg.id, x: msg.x, y: msg.y, visible: msg.visible };
            applyCursorRef.current();
            break;
          case "hello": {
            if (msg.version !== PROTOCOL_VERSION) {
              handleUnsupportedVersion();
              return;
            }
            const allowCtrl = Boolean(msg.controlAllowed && !protocolErrorRef.current);
            const allowClip = Boolean(msg.clipboardAllowed && allowCtrl);
            setDisplays(msg.displays);
            const wanted = resolveDisplay(msg.displays, display);
            if (wanted !== display) {
              // The remembered monitor is gone (or the host lists none): fall back to the primary one.
              setDisplay(wanted);
              return;
            }
            if (wanted !== 0) sendControl({ type: "display", index: wanted });
            controlAllowedRef.current = allowCtrl;
            clipboardAllowedRef.current = allowClip;
            setControlAllowed(allowCtrl);
            setClipboardAllowed(allowClip);
            if (!allowCtrl) {
              stopHeartbeat();
              resetControlToReadOnly("readonly");
            } else if (!allowClip && clipboardEnabledRef.current) {
              clipboardEnabledRef.current = false;
              setClipboardEnabled(false);
              sessionRef.current.resetClipboardState();
            }
            break;
          }
          case "control": {
            if (msg.state === "granted") {
              if (controlStateRef.current === "granted") return;
              if (controlStateRef.current !== "acquiring" || !frameRef.current || !controlAllowedRef.current || protocolErrorRef.current) {
                sendControl({ type: "release" });
                resetControlToReadOnly("readonly");
                return;
              }
              controlStateRef.current = "granted";
              setControlState("granted");
              setStatusError(undefined);
              startHeartbeat();
              const pending = sessionRef.current.flushPendingClick(frameRef.current);
              for (const item of pending) {
                sendControl(item);
              }
            } else if (msg.state === "busy") {
              stopHeartbeat();
              resetControlToReadOnly("busy");
            } else {
              stopHeartbeat();
              resetControlToReadOnly("readonly");
            }
            break;
          }
          case "clipboard": {
            if (
              controlStateRef.current !== "granted" ||
              !clipboardEnabledRef.current ||
              !clipboardAllowedRef.current
            ) {
              return;
            }
            setClipboardDraft(msg.text);
            const isNew = sessionRef.current.acceptRemoteClipboard(msg.text, msg.revision);
            if (!isNew) return;
            if (!document.hidden && navigator.clipboard?.writeText) {
              const epoch = clipboardEpochRef.current;
              void navigator.clipboard.writeText(msg.text).catch(() => {
                if (stopped || epoch !== clipboardEpochRef.current) return;
                setClipboardNotice(text.screenClipboardWriteFallback);
                setShowClipboardPanel(true);
              });
            } else {
              setClipboardNotice(text.screenClipboardWriteFallback);
            }
            break;
          }
          case "ack": {
            if (controlStateRef.current !== "granted" || !clipboardEnabledRef.current || !clipboardAllowedRef.current) return;
            const pasteMsgs = sessionRef.current.consumeClipboardAck(msg.id);
            for (const item of pasteMsgs) {
              sendControl(item);
            }
            break;
          }
          case "error": {
            if (msg.code === "input_blocked") {
              // Non-fatal: the host keeps the lease and resends this while input stays blocked.
              const hint = text.screenInputBlocked;
              setStatusError(hint);
              window.clearTimeout(inputBlockedTimerRef.current);
              inputBlockedTimerRef.current = window.setTimeout(() => setStatusError((cur) => (cur === hint ? undefined : cur)), INPUT_BLOCKED_HINT_MS);
              break;
            }
            setStatusError(msg.message || msg.code);
            break;
          }
        }
      };

      controlSocket.onclose = () => {
        if (stopped) return;
        stopHeartbeat();
        if (controlSocketRef.current === controlSocket) {
          controlSocketRef.current = null;
        }
        controlAllowedRef.current = false;
        clipboardAllowedRef.current = false;
        setControlAllowed(false);
        setClipboardAllowed(false);
        resetControlToReadOnly("readonly");
        resetRemoteCursor();
        controlRetry = setTimeout(connectControl, 2000);
      };
    };

    const onWindowBlur = () => {
      releaseControl();
    };
    const onVisibilityChange = () => {
      if (document.hidden) {
        releaseControl();
      }
    };

    window.addEventListener("blur", onWindowBlur);
    document.addEventListener("visibilitychange", onVisibilityChange);
    if(!hardware)connectStream();
    connectControl();

    return () => {
      stopped = true;
      clipboardEpochRef.current++;
      window.removeEventListener("blur", onWindowBlur);
      document.removeEventListener("visibilitychange", onVisibilityChange);
      clearTimeout(streamRetry);
      clearTimeout(controlRetry);
      stopHeartbeat();
      cancelQueuedMove();
      if (controlStateRef.current === "granted" || controlStateRef.current === "acquiring") {
        const drained = sessionRef.current.drainHeldInputs(frameRef.current);
        for (const item of drained) {
          sendControl(item);
        }
        sendControl({ type: "release" });
      }
      sessionRef.current.resetAll();
      decoderQueue?.dispose();
      if (streamSocket) {
        streamSocket.onclose = null;
        streamSocket.close();
      }
      if (controlSocket) {
        controlSocket.onclose = null;
        controlSocket.close();
      }
      controlSocketRef.current = null;
      frameRef.current = null;
      setFrameSize(null);
      setImage(undefined);
    };
  }, [machine, isRemoteDesktop, hardware,lowLatency, display]);

  const getPointerCoords = (clientX: number, clientY: number, clamp: boolean) => {
    const imgEl = hardware ? (lowLatency?canvasRef.current:videoRef.current) : imageRef.current;
    const currentFrame = frameRef.current;
    if (!imgEl || !currentFrame) return null;
    const rect = imgEl.getBoundingClientRect();
    return mapPointerToFrame(clientX, clientY, rect, currentFrame, {
      mode: scaleMode,
      clamp,
    });
  };

  const requestAcquire = () => {
    if (!isRemoteDesktop || !frameRef.current || !controlAllowedRef.current || protocolErrorRef.current) return false;
    if (controlStateRef.current === "granted") return true;
    if (controlStateRef.current !== "acquiring") {
      if (!sendControl({ type: "acquire" })) return false;
      controlStateRef.current = "acquiring";
      setControlState("acquiring");
      setStatusError(undefined);
    }
    return true;
  };

  const handlePointerDown = (e: PointerEvent<HTMLDivElement>) => {
    if (!isRemoteDesktop || !image || !frameRef.current) return;
    if (e.pointerType === "touch" && !touchControlRef.current) {
      // The canvas pans on touch events; this only keeps the tap from moving focus out, which would drop control.
      e.preventDefault();
      return;
    }
    const button = remoteButton(e, touchRightRef.current);
    if (!isPointerButton(button)) return;

    const coords = getPointerCoords(e.clientX, e.clientY, false);
    // Clicking in letterbox black bars (黑邊) or resize gutter does not click the remote screen.
    if (!coords) return;

    e.preventDefault();
    focusInteractiveSurface();
    try {
      e.currentTarget.setPointerCapture(e.pointerId);
    } catch {
      // Ignore if synthetic event in test has no active pointerId.
    }

    if (controlStateRef.current === "granted") {
      flushQueuedMove();
      sendControl(sessionRef.current.recordPointerDown(button, coords));
      return;
    }

    if (controlAllowedRef.current && !protocolErrorRef.current) {
      sessionRef.current.startPendingClick(button, coords);
      requestAcquire();
    }
  };

  const handlePointerMove = (e: PointerEvent<HTMLDivElement>) => {
    if (!isRemoteDesktop || !image || !frameRef.current) return;
    if (e.pointerType === "touch" && !touchControlRef.current) return;
    const hasHeld = sessionRef.current.heldButtons.size > 0;

    if (controlStateRef.current === "acquiring" && sessionRef.current.pendingClick) {
      const coords = getPointerCoords(e.clientX, e.clientY, true);
      if (coords) sessionRef.current.updatePendingClickMove(coords);
      return;
    }

    if (controlStateRef.current !== "granted") return;
    const coords = getPointerCoords(e.clientX, e.clientY, hasHeld);
    if (!coords) return;

    const moveMsg = sessionRef.current.recordPointerMove(coords);
    if (moveRafRef.current === null) {
      sendControl(moveMsg);
      moveRafRef.current = requestAnimationFrame(() => {
        moveRafRef.current = null;
        const latest = queuedMoveRef.current;
        queuedMoveRef.current = null;
        if (latest && controlStateRef.current === "granted") {
          sendControl(latest);
        }
      });
    } else {
      queuedMoveRef.current = moveMsg;
    }
  };

  const handlePointerUp = (e: PointerEvent<HTMLDivElement>) => {
    if (e.pointerType === "touch" && !touchControlRef.current) return;
    const button = remoteButton(e, touchRightRef.current);
    if (!isRemoteDesktop || !isPointerButton(button)) return;
    if (button === 2 && e.pointerType === "touch") setTouchRight(false);

    preventBrowserNavButtons(e);

    if (sessionRef.current.pendingClick && sessionRef.current.pendingClick.button === button) {
      const coords =
        getPointerCoords(e.clientX, e.clientY, true) ?? {
          x: sessionRef.current.pendingClick.lastX,
          y: sessionRef.current.pendingClick.lastY,
          width: sessionRef.current.pendingClick.width,
          height: sessionRef.current.pendingClick.height,
        };
      sessionRef.current.finishPendingClickUp(button, coords);
    }

    if (controlStateRef.current === "granted" && sessionRef.current.heldButtons.has(button)) {
      flushQueuedMove();
      const coords =
        getPointerCoords(e.clientX, e.clientY, true) ??
        sessionRef.current.lastPointer ?? {
          x: 0,
          y: 0,
          width: frameRef.current?.width ?? 1,
          height: frameRef.current?.height ?? 1,
        };
      const upMsg = sessionRef.current.recordPointerUp(button, coords);
      if (upMsg) sendControl(upMsg);
    }

    if (sessionRef.current.heldButtons.size === 0) {
      try {
        if (e.currentTarget.hasPointerCapture?.(e.pointerId)) {
          e.currentTarget.releasePointerCapture(e.pointerId);
        }
      } catch {
        // Ignore
      }
    }
  };

  const handlePointerCancel = () => {
    sendHeldRelease();
  };

  const handleLostPointerCapture = () => {
    if (sessionRef.current.heldButtons.size > 0) {
      sendHeldRelease();
    } else if (sessionRef.current.pendingClick && !sessionRef.current.pendingClick.released) {
      sessionRef.current.pendingClick = null;
    }
  };

  const handleWheel = (e: WheelEvent<HTMLDivElement>) => {
    e.stopPropagation();
    if (!isRemoteDesktop || controlStateRef.current !== "granted" || !frameRef.current) return;
    const coords = getPointerCoords(e.clientX, e.clientY, false);
    if (!coords) return;
    const delta = normalizeWheelDelta(e);
    if (!delta) return;
    flushQueuedMove();
    sendControl({
      type: "wheel",
      dx: delta.dx,
      dy: delta.dy,
      x: coords.x,
      y: coords.y,
      width: coords.width,
      height: coords.height,
    });
  };

  const triggerClipboardSetAndPaste = (rawText: string) => {
    const valid = validateClipboardText(rawText);
    if (!valid.ok) {
      if (valid.reason === "too_large") {
        setStatusError(text.screenClipboardTooLarge);
      }
      return false;
    }
    setStatusError(undefined);
    setClipboardDraft(valid.text);
    const prepared = sessionRef.current.prepareClipboardSet(valid.text, { pasteAfterAck: true });
    if (!prepared) return false;
    flushQueuedMove();
    return sendControl(prepared.message);
  };

  const openManualPasteFallback = () => {
    sendHeldRelease();
    setShowClipboardPanel(true);
    setClipboardNotice(text.screenClipboardPermissionFallback);
    setTimeout(() => {
      manualClipboardRef.current?.focus();
    }, 0);
  };

  const handleKeyDown = (e: KeyboardEvent<HTMLDivElement>) => {
    e.stopPropagation();
    if (e.key === "F6" && e.ctrlKey && e.shiftKey) {
      e.preventDefault();
      releaseControl();
      faceRef.current?.closest<HTMLElement>(".react-flow__node")?.focus();
      return;
    }
    if (!isRemoteDesktop || controlStateRef.current !== "granted") return;
    if (composingRef.current || e.nativeEvent.isComposing || e.key === "Process" || e.keyCode === 229) {
      return;
    }

    // Intercept Ctrl+V when session clipboard sharing is enabled.
    if (
      e.code === "KeyV" &&
      e.ctrlKey &&
      !e.shiftKey &&
      !e.altKey &&
      !e.metaKey &&
      clipboardEnabledRef.current &&
      clipboardAllowedRef.current
    ) {
      e.preventDefault();
      handledKeyDownRef.current = true;
      queueMicrotask(() => {
        handledKeyDownRef.current = false;
      });
      if (navigator.clipboard?.readText) {
        const epoch = clipboardEpochRef.current;
        void navigator.clipboard
          .readText()
          .then((clipText) => {
            if (epoch !== clipboardEpochRef.current || controlStateRef.current !== "granted" || !clipboardEnabledRef.current || !clipboardAllowedRef.current) return;
            triggerClipboardSetAndPaste(clipText);
          })
          .catch(() => {
            if (epoch !== clipboardEpochRef.current) return;
            openManualPasteFallback();
          });
      } else {
        openManualPasteFallback();
      }
      return;
    }

    if (isAllowedKeyCode(e.code)) {
      e.preventDefault();
      handledKeyDownRef.current = true;
      queueMicrotask(() => {
        handledKeyDownRef.current = false;
      });
      flushQueuedMove();
      const msg = sessionRef.current.recordKeyDown(e.code);
      if (msg) sendControl(msg);
    }
  };

  const handleKeyUp = (e: KeyboardEvent<HTMLDivElement>) => {
    e.stopPropagation();
    if (!isRemoteDesktop) return;
    if (sessionRef.current.heldKeys.has(e.code)) {
      e.preventDefault();
      flushQueuedMove();
      const msg = sessionRef.current.recordKeyUp(e.code);
      if (msg) sendControl(msg);
    }
  };

  const handleCompositionStart = () => {
    composingRef.current = true;
  };

  const handleCompositionEnd = (e: CompositionEvent<HTMLDivElement>) => {
    composingRef.current = false;
    justComposedRef.current = true;
    queueMicrotask(() => {
      justComposedRef.current = false;
    });
    if (imeInputRef.current) imeInputRef.current.value = "";
    if (!isRemoteDesktop || controlStateRef.current !== "granted") return;
    if (!e.data) return;
    const valid = validateTextInput(e.data);
    if (!valid.ok) {
      if (valid.reason === "too_large") setStatusError(text.screenInputTextTooLarge);
      return;
    }
    setStatusError(undefined);
    flushQueuedMove();
    sendControl({ type: "text", text: valid.text });
  };

  const handleBeforeInput = (e: FormEvent<HTMLDivElement>) => {
    if (composingRef.current || justComposedRef.current || handledKeyDownRef.current) return;
    if (!isRemoteDesktop || controlStateRef.current !== "granted") return;
    const native = e.nativeEvent as InputEvent;
    if (native.isComposing || native.inputType === "insertFromComposition") return;
    const dataText = native.data;
    if (typeof dataText === "string" && dataText.length > 0) {
      e.preventDefault();
      if (imeInputRef.current) imeInputRef.current.value = "";
      const valid = validateTextInput(dataText);
      if (!valid.ok) {
        if (valid.reason === "too_large") setStatusError(text.screenInputTextTooLarge);
        return;
      }
      setStatusError(undefined);
      flushQueuedMove();
      sendControl({ type: "text", text: valid.text });
    }
  };

  const handlePasteEvent = (e: ClipboardEvent<HTMLDivElement>) => {
    if (!isRemoteDesktop || controlStateRef.current !== "granted") return;
    if (!clipboardEnabledRef.current || !clipboardAllowedRef.current) return;
    const pasted = e.clipboardData?.getData("text/plain");
    if (typeof pasted === "string") {
      e.preventDefault();
      triggerClipboardSetAndPaste(pasted);
    }
  };

  const handleDisplayBlur = () => {
    // Always release held keys and mouse buttons on any focus change, including toolbar clicks.
    sendHeldRelease();
  };

  const handleFaceBlur = (e: FocusEvent<HTMLDivElement>) => {
    const nextTarget = e.relatedTarget as Node | null;
    if (!nextTarget || !faceRef.current?.contains(nextTarget)) {
      releaseControl();
    }
  };

  const toggleControl = () => {
    sendHeldRelease();
    if (controlState === "granted" || controlState === "acquiring") {
      releaseControl();
    } else if (requestAcquire()) {
      focusInteractiveSurface();
    }
  };

  const toggleClipboardSharing = () => {
    sendHeldRelease();
    if (controlStateRef.current !== "granted" || !clipboardAllowedRef.current) return;
    const next = !clipboardEnabledRef.current;
    clipboardEnabledRef.current = next;
    setClipboardEnabled(next);
    setClipboardNotice(undefined);
    if (!next) {
      sessionRef.current.resetClipboardState();
    }
    sendControl({ type: "clipboard-enable", enabled: next });
    focusInteractiveSurface();
  };

  const handleFetchRemoteClipboard = () => {
    sendHeldRelease();
    if (controlStateRef.current !== "granted" || !clipboardEnabledRef.current || !clipboardAllowedRef.current) return;
    sendControl({ type: "clipboard-get" });
  };

  const handleWriteRemoteClipboard = () => {
    sendHeldRelease();
    if (controlStateRef.current !== "granted" || !clipboardEnabledRef.current || !clipboardAllowedRef.current) return;
    const valid = validateClipboardText(clipboardDraft);
    if (!valid.ok) {
      if (valid.reason === "too_large") setStatusError(text.screenClipboardTooLarge);
      return;
    }
    setStatusError(undefined);
    const prepared = sessionRef.current.prepareClipboardSet(valid.text, { pasteAfterAck: false });
    if (prepared) {
      sendControl(prepared.message);
    }
  };

  const handlePasteRemoteClipboard = () => {
    sendHeldRelease();
    if (controlStateRef.current !== "granted" || !clipboardEnabledRef.current || !clipboardAllowedRef.current) return;
    focusInteractiveSurface();
    triggerClipboardSetAndPaste(clipboardDraft);
  };

  const sendSpecialKeys = (codes: readonly string[]) => {
    sendHeldRelease();
    if (controlStateRef.current !== "granted") return;
    for (const msg of chordMessages(codes)) sendControl(msg);
    focusInteractiveSurface();
  };

  const selectDisplay = (index: number) => {
    if (!machine || index === display) return;
    sendHeldRelease();
    saveDisplayChoice(machine, index);
    setStatusError(undefined);
    setDisplay(index);
  };

  const toggleFullscreen = () => {
    sendHeldRelease();
    const el = faceRef.current;
    if (!el) return;
    if (document.fullscreenElement === el) {
      void document.exitFullscreen?.().catch(() => {});
    } else {
      void el.requestFullscreen?.().catch(() => {});
    }
  };

  const statusBadgeText = !isRemoteDesktop
    ? text.screenLegacyReadOnly
    : controlState === "granted"
      ? text.screenControlling
      : controlState === "acquiring"
        ? text.screenAcquiring
        : controlState === "busy"
          ? text.screenBusy
          : text.screenReadOnly;

  const controlDisabledReason = !isRemoteDesktop
    ? text.screenControlLegacyReason
    : protocolError
      ? protocolError
      : !controlAllowed
        ? text.screenControlDisabledReason
        : !image ? text.noSignal : undefined;

  const clipboardDisabledReason = !isRemoteDesktop
    ? text.screenControlLegacyReason
    : !clipboardAllowed
      ? text.screenClipboardDisabledHost
      : controlState !== "granted"
        ? text.screenClipboardNeedControl
        : undefined;

  return (
    <div
      ref={faceRef}
      className={`screen-face nodrag${isFullscreen ? " fullscreen" : ""}`}
      onKeyDown={(e) => e.stopPropagation()}
      onKeyUp={(e) => e.stopPropagation()}
      onBlur={handleFaceBlur}
    >
      {machine && (
        <div className="screen-toolbar" role="toolbar" aria-label={text.screenToolbar}>
          <span className={`screen-badge ${controlState}`} role="status">
            {statusBadgeText}
          </span>
          {isRemoteDesktop && displays.length > 1 && (
            <label>
              {text.screenDisplay}
              <select value={display} onChange={(e) => selectDisplay(Number(e.target.value))}>
                {displays.map((d) => (
                  <option key={d.index} value={d.index}>
                    {`${d.index + 1}: ${d.width}×${d.height}${d.primary ? ` (${text.screenDisplayPrimary})` : ""}`}
                  </option>
                ))}
              </select>
            </label>
          )}
          <button
            type="button"
            aria-pressed={controlState === "granted" || controlState === "acquiring"}
            disabled={Boolean(controlDisabledReason)}
            title={controlDisabledReason ?? text.screenReservedKeysHint}
            onClick={toggleControl}
          >
            {controlState === "granted" || controlState === "acquiring"
              ? text.screenReleaseControl
              : text.screenTakeControl}
          </button>
          <button
            type="button"
            aria-pressed={clipboardEnabled}
            disabled={Boolean(clipboardDisabledReason)}
            title={clipboardDisabledReason}
            onClick={toggleClipboardSharing}
          >
            {text.screenShareClipboard}
          </button>
          <button
            type="button"
            aria-pressed={showClipboardPanel}
            disabled={!isRemoteDesktop}
            title={!isRemoteDesktop ? text.screenControlLegacyReason : undefined}
            onClick={() => {
              sendHeldRelease();
              setShowClipboardPanel((v) => !v);
            }}
          >
            {text.screenClipboardManual}
          </button>
          <button
            type="button"
            aria-pressed={scaleMode === "original"}
            onClick={() => {
              sendHeldRelease();
              setScaleMode((m) => (m === "fit" ? "original" : "fit"));
            }}
          >
            {scaleMode === "fit" ? text.screenOriginalSize : text.screenFitWindow}
          </button>
          {controlState === "granted" &&
            SPECIAL_KEY_CHORDS.map((chord) => (
              <button
                key={chord.id}
                type="button"
                title={text.screenSpecialKeys}
                onClick={() => sendSpecialKeys(chord.codes)}
              >
                {specialKeyLabels[chord.id]}
              </button>
            ))}
          {isRemoteDesktop && (
            <span className="touch-only screen-touch-modes">
              <button type="button" aria-pressed={touchControl} title={text.screenTouchControlHint} onClick={() => { sendHeldRelease(); setTouchControl((v) => !v); setTouchRight(false); }}>
                {touchControl ? text.screenTouchControl : text.screenTouchPan}
              </button>
              {touchControl && (
                <button type="button" aria-pressed={touchRight} onClick={() => setTouchRight((v) => !v)}>
                  {text.screenTouchRightClick}
                </button>
              )}
            </span>
          )}
          <button type="button" aria-pressed={isFullscreen} onClick={toggleFullscreen}>
            {isFullscreen ? text.screenExitFullscreen : text.screenFullscreen}
          </button>
        </div>
      )}

      {machine && isRemoteDesktop && <form className="screen-toolbar" onSubmit={(e)=>{
        e.preventDefault();
        if(!validVideoProfile(videoDraft)){setStatusError(text.screenVideoInvalid);return;}
        releaseControl();frameRef.current=null;setFrameSize(null);setImage(undefined);setStatusError(undefined);
        setVideoProfile({...videoDraft});setVideoGeneration((v)=>v+1);setHardware(true);
      }}>
        <label>{text.screenStreamWidth}<input type="number" min="128" max="7680" step="1" value={videoDraft.width} onChange={(e)=>setVideoDraft({...videoDraft,width:Number(e.target.value)})}/></label>
        <label>{text.screenStreamHeight}<input type="number" min="128" max="7680" step="1" value={videoDraft.height} onChange={(e)=>setVideoDraft({...videoDraft,height:Number(e.target.value)})}/></label>
        <label>FPS<input type="number" min="1" max="60" step="1" value={videoDraft.fps} onChange={(e)=>setVideoDraft({...videoDraft,fps:Number(e.target.value)})}/></label>
        <label title={directAvailable?undefined:text.screenDirectRequires}><input type="checkbox" checked={lowLatency} disabled={!directAvailable} onChange={(e)=>{releaseControl();frameRef.current=null;setImage(undefined);setLowLatency(e.target.checked)}}/>{text.screenDirectMode}</label>
        <button type="submit">{text.screenVideoApply}</button>
        {hardware && <button type="button" onClick={()=>{releaseControl();setHardware(false);setImage(undefined);setStatusError(undefined);}}>{text.screenVideoJPEG}</button>}
      </form>}
      {machine && isRemoteDesktop && <p className="sub">{text.screenVideoRequirements}</p>}

      {machine && isRemoteDesktop && showClipboardPanel && (
        <div className="screen-clipboard-panel">
          {clipboardNotice && (
            <p className="sub" role="status">
              {clipboardNotice}
            </p>
          )}
          <textarea
            ref={manualClipboardRef}
            aria-label={text.screenClipboardTextLabel}
            rows={2}
            value={clipboardDraft}
            onChange={(e) => setClipboardDraft(e.target.value)}
          />
          <div className="screen-clipboard-actions">
            <button
              type="button"
              disabled={controlState !== "granted" || !clipboardEnabled || !clipboardAllowed}
              title={clipboardDisabledReason}
              onClick={handleFetchRemoteClipboard}
            >
              {text.screenClipboardFetchRemote}
            </button>
            <button
              type="button"
              disabled={controlState !== "granted" || !clipboardEnabled || !clipboardAllowed}
              title={clipboardDisabledReason}
              onClick={handleWriteRemoteClipboard}
            >
              {text.screenClipboardSendRemote}
            </button>
            <button
              type="button"
              disabled={controlState !== "granted" || !clipboardEnabled || !clipboardAllowed}
              title={clipboardDisabledReason}
              onClick={handlePasteRemoteClipboard}
            >
              {text.screenClipboardPasteRemote}
            </button>
          </div>
        </div>
      )}

      {(protocolError || statusError) && (
        <p className="status error" role="alert">
          {protocolError ?? statusError}
        </p>
      )}

      <div
        ref={displayRef}
        className={`screen-display nodrag nowheel scale-${scaleMode}${controlState === "granted" ? " controlling" : ""}${touchControl ? " touch-control nopan" : ""}`}
        onPointerEnter={() => {
          pointerOverRef.current = true;
          applyCursor();
        }}
        onPointerLeave={() => {
          pointerOverRef.current = false;
          applyCursor();
        }}
        onPointerDown={handlePointerDown}
        onPointerMove={handlePointerMove}
        onPointerUp={handlePointerUp}
        onPointerCancel={handlePointerCancel}
        onLostPointerCapture={handleLostPointerCapture}
        onWheel={handleWheel}
        onMouseUp={preventBrowserNavButtons}
        onAuxClick={preventBrowserNavButtons}
        onContextMenu={(e) => {
          if (!isRemoteDesktop) return;
          // Right-click goes to the remote computer; keep it from opening the canvas node menu.
          e.preventDefault();
          e.stopPropagation();
        }}
        onKeyDown={handleKeyDown}
        onKeyUp={handleKeyUp}
        onCompositionStart={handleCompositionStart}
        onCompositionEnd={handleCompositionEnd}
        onBeforeInput={handleBeforeInput}
        onPaste={handlePasteEvent}
        onBlur={handleDisplayBlur}
      >
        {isRemoteDesktop && (
          <textarea
            ref={imeInputRef}
            className="screen-ime-input"
            aria-label={text.screenInteractiveSurface}
            aria-description={text.screenLeaveHint}
            autoCapitalize="off"
            autoComplete="off"
            autoCorrect="off"
            spellCheck={false}
            tabIndex={0}
          />
        )}
        {machine && hardware && lowLatency ? <DirectVideo machine={machine} profile={videoProfile} display={display} generation={videoGeneration} canvasRef={canvasRef} original={scaleMode==="original"} onReady={(width,height)=>{frameRef.current={width,height};setFrameSize({width,height});setImage("hardware-video");setStatusError(undefined);}} onClosed={(message)=>{releaseControl();frameRef.current=null;setFrameSize(null);setImage(undefined);setStatusError(message);}}/> : machine && hardware ? <HardwareVideo machine={machine} profile={videoProfile} display={display} generation={videoGeneration} videoRef={videoRef} original={scaleMode==="original"} onReady={(width,height)=>{frameRef.current={width,height};setFrameSize({width,height});setImage("hardware-video");setStatusError(undefined);}} onClosed={(message)=>{releaseControl();frameRef.current=null;setFrameSize(null);setImage(undefined);setStatusError(message);}}/> : machine && image ? (
          <img
            ref={imageRef}
            src={image}
            alt={text.screenView}
            draggable={false}
            style={
              scaleMode === "original" && frameSize
                ? { width: `${frameSize.width}px`, height: `${frameSize.height}px` }
                : undefined
            }
          />
        ) : (
          <p role="status">{supported === false ? text.screenUnsupported : text.noSignal}</p>
        )}
        {isRemoteDesktop && <img ref={cursorOverlayRef} className="screen-remote-cursor" alt="" draggable={false} />}
        <span className="sub">{text.resizeScreen}</span>
      </div>
    </div>
  );
}
