import { useEffect, useRef, useState, type RefObject } from "react";
import type { VideoProfile } from "./HardwareVideo";
import { text } from "../i18n";
// Hardware decoders normally hold a few frames; only a backlog of about half a second means the stream is stuck.
const minStuckQueue = 8;
export function DirectVideo({ machine, profile, display, generation, canvasRef, original, onReady, onClosed }: {
    machine: string;
    profile: VideoProfile;
    display: number;
    generation: number;
    canvasRef: RefObject<HTMLCanvasElement | null>;
    original: boolean;
    onReady: (width: number, height: number) => void;
    onClosed: (message: string) => void;
}) {
    const callbacks = useRef({ onReady, onClosed });
    callbacks.current = { onReady, onClosed };
    const [stats, setStats] = useState(text.screenVideoStarting);
    const [source, setSource] = useState<{
        width: number;
        height: number;
    }>();
    useEffect(() => {
        const canvas = canvasRef.current, context = canvas?.getContext("2d", { alpha: false, desynchronized: true });
        if (!canvas || !context)
            return;
        let stopped = false, failed = false, socket: WebSocket | undefined, decoder: VideoDecoder | undefined;
        let waitingKey = true, ready = false, rtt = NaN;
        let frames = 0, statsAt = performance.now(), incoming = 0, resets = 0, outputs = 0, dropped = 0;
        let pending: { frame: VideoFrame; receivedAt: number } | undefined, drawId = 0;
        const stuckQueue = Math.max(minStuckQueue, Math.round(profile.fps / 2));
        for (const key of Object.keys(canvas.dataset))
            delete canvas.dataset[key];
        setStats(text.screenVideoStarting);
        let dimensions: {
            width: number;
            height: number;
            sourceWidth: number;
            sourceHeight: number;
        } | undefined;
        const config: VideoDecoderConfig = { codec: "avc1.4D4034", hardwareAcceleration: "prefer-hardware", optimizeForLatency: true };
        const arrivals = new Map<number, number>();
        const fail = (message: string) => {
            if (stopped || failed)
                return;
            failed = true;
            discardPending();
            socket?.close();
            if (decoder && decoder.state !== "closed")
                decoder.close();
            callbacks.current.onClosed(message);
        };
        const discardPending = () => {
            cancelAnimationFrame(drawId);
            drawId = 0;
            pending?.frame.close();
            pending = undefined;
        };
        const draw = (frame: VideoFrame, receivedAt: number) => {
            try {
                if (canvas.width !== frame.displayWidth || canvas.height !== frame.displayHeight) {
                    canvas.width = frame.displayWidth;
                    canvas.height = frame.displayHeight;
                }
                context.drawImage(frame, 0, 0);
                if (!ready && dimensions) {
                    ready = true;
                    frames = 0;
                    statsAt = performance.now();
                    callbacks.current.onReady(dimensions.sourceWidth, dimensions.sourceHeight);
                }
                const queueMs = performance.now() - receivedAt;
                frames++;
                const now = performance.now();
                if (now - statsAt >= 1000) {
                    setStats(`${canvas.width}×${canvas.height} · ${(frames * 1000 / (now - statsAt)).toFixed(1)} ${text.screenDrawnFPS} · ${Math.round(queueMs)} ms ${text.screenReceiveDraw} · RTT ${Number.isFinite(rtt) ? Math.round(rtt) : "…"} ms · WebCodecs / TCP`);
                    canvas.dataset.frames = String(Number(canvas.dataset.frames || 0) + frames);
                    canvas.dataset.queueMs = String(queueMs);
                    canvas.dataset.sampleAt = String(now);
                    canvas.dataset.incoming = String(incoming);
                    canvas.dataset.resets = String(resets);
                    canvas.dataset.outputs = String(outputs);
                    canvas.dataset.dropped = String(dropped);
                    frames = 0;
                    statsAt = now;
                }
            }
            catch {
                fail(text.screenVideoFailed);
            }
            finally {
                frame.close();
            }
        };
        const open = async () => {
            try {
                if (!await VideoDecoder.isConfigSupported(config).then((r) => r.supported)) {
                    if (profile.width * profile.height > 1920 * 1080) {
                        fail(text.screenDirectNoHardware);
                        return;
                    }
                    config.hardwareAcceleration = "no-preference";
                }
                if (!await VideoDecoder.isConfigSupported(config).then((r) => r.supported)) {
                    fail(text.screenVideoUnsupported);
                    return;
                }
            }
            catch {
                fail(text.screenVideoUnsupported);
                return;
            }
            if (stopped)
                return;
            try {
                decoder = new VideoDecoder({ output: (frame) => {
                        outputs++;
                        if (stopped || failed) {
                            frame.close();
                            return;
                        }
                        const arrival = arrivals.get(frame.timestamp) ?? performance.now();
                        arrivals.delete(frame.timestamp);
                        // Draw only the newest frame once per display refresh; a superseded frame is closed unseen.
                        if (pending) {
                            dropped++;
                            pending.frame.close();
                        }
                        pending = { frame, receivedAt: arrival };
                        if (!drawId)
                            drawId = requestAnimationFrame(() => {
                                drawId = 0;
                                const next = pending;
                                pending = undefined;
                                if (next)
                                    draw(next.frame, next.receivedAt);
                            });
                    }, error: () => fail(text.screenVideoFailed) });
                decoder.configure(config);
            }
            catch {
                fail(text.screenVideoUnsupported);
                return;
            }
            const endpoint = new URL(`/api/v1/m/${encodeURIComponent(machine)}/screen/video/ws`, location.href);
            endpoint.protocol = location.protocol === "https:" ? "wss:" : "ws:";
            for (const [key, value] of Object.entries(profile))
                endpoint.searchParams.set(key, String(value));
            if (display)
                endpoint.searchParams.set("display", String(display));
            endpoint.searchParams.set("format", "annexb");
            socket = new WebSocket(endpoint);
            socket.binaryType = "arraybuffer";
            socket.onmessage = (event: MessageEvent<unknown>) => {
                if (stopped || failed || !decoder)
                    return;
                if (typeof event.data === "string") {
                    try {
                        const m = JSON.parse(event.data);
                        if (m.type === "video_error" && typeof m.message === "string") {
                            fail(m.message);
                            return;
                        }
                        if (m.type === "pong" && typeof m.t === "number") {
                            rtt = performance.now() - m.t;
                            return;
                        }
                        if (dimensions || m.type !== "video" || m.version !== 2 || m.format !== "annexb" || ![m.width, m.height, m.sourceWidth, m.sourceHeight].every((v: unknown) => typeof v === "number" && Number.isInteger(v) && v > 0 && v <= 32768) || m.width * m.height > 3840 * 2160)
                            throw new Error();
                        dimensions = m;
                        setSource({ width: m.sourceWidth, height: m.sourceHeight });
                    }
                    catch {
                        fail(text.screenVideoUnsupported);
                    }
                    return;
                }
                if (!(event.data instanceof ArrayBuffer) || event.data.byteLength <= 9 || event.data.byteLength > 8 * 1024 * 1024 + 9 || !dimensions) {
                    fail(text.screenVideoFailed);
                    return;
                }
                const bytes = new Uint8Array(event.data), key = bytes[0] === 1;
                if (bytes[0] > 1) {
                    fail(text.screenVideoFailed);
                    return;
                }
                incoming++;
                const timestamp = Number(new DataView(event.data).getBigUint64(1));
                if (!Number.isSafeInteger(timestamp)) {
                    fail(text.screenVideoFailed);
                    return;
                }
                if (decoder.decodeQueueSize > stuckQueue) {
                    // Far behind: skip to the next keyframe instead of decoding a backlog nobody will see.
                    resets++;
                    decoder.reset();
                    decoder.configure(config);
                    arrivals.clear();
                    discardPending();
                    waitingKey = true;
                }
                if (waitingKey && !key)
                    return;
                waitingKey = false;
                // Timestamps are media time, not wall time; receipt-to-draw timing is local only.
                arrivals.set(timestamp, performance.now());
                try {
                    decoder.decode(new EncodedVideoChunk({ type: key ? "key" : "delta", timestamp, data: bytes.subarray(9) }));
                }
                catch {
                    fail(text.screenVideoFailed);
                }
            };
            socket.onclose = () => fail(text.screenVideoFailed);
            socket.onerror = () => fail(text.screenVideoFailed);
        };
        const timer = setTimeout(() => void open(), 250);
        const ping = setInterval(() => {
            if (socket?.readyState === WebSocket.OPEN)
                socket.send(JSON.stringify({ type: "ping", t: performance.now() }));
        }, 1000);
        return () => {
            stopped = true;
            clearTimeout(timer);
            clearInterval(ping);
            socket?.close();
            arrivals.clear();
            discardPending();
            if (decoder && decoder.state !== "closed")
                decoder.close();
        };
    }, [machine, profile.width, profile.height, profile.fps, display, generation, canvasRef]);
    return <><canvas ref={canvasRef} aria-label={text.screenView} style={original && source ? { width: source.width, height: source.height } : undefined}/><span className="screen-video-stats" role="status">{stats}</span></>;
}
