import { useEffect, useRef, useState, type RefObject } from "react";
import { text } from "../i18n";
export type VideoProfile = {
    width: number;
    height: number;
    fps: number;
};
export function validVideoProfile(p: VideoProfile): boolean {
    return [p.width, p.height, p.fps].every(Number.isInteger) && p.width >= 128 && p.height >= 128 && p.width <= 7680 && p.height <= 7680 && p.width * p.height <= 3840 * 2160 && p.fps >= 1 && p.fps <= 60;
}
export function HardwareVideo({ machine, profile, display, generation, videoRef, original, onReady, onClosed }: {
    machine: string;
    profile: VideoProfile;
    display: number;
    generation: number;
    videoRef: RefObject<HTMLVideoElement | null>;
    original: boolean;
    onReady: (width: number, height: number) => void;
    onClosed: (message: string) => void;
}) {
    const callbacks = useRef({ onReady, onClosed });
    callbacks.current = { onReady, onClosed };
    const [stats, setStats] = useState("");
    const [size, setSize] = useState<{
        width: number;
        height: number;
    }>();
    useEffect(() => {
        const video = videoRef.current;
        if (!video)
            return;
        if (typeof MediaSource === "undefined" || typeof video.requestVideoFrameCallback !== "function") {
            callbacks.current.onClosed(text.screenVideoUnsupported);
            return;
        }
        let stopped = false, failed = false, socket: WebSocket | undefined, source: SourceBuffer | undefined;
        const media = new MediaSource(), url = URL.createObjectURL(media);
        const queue: ArrayBuffer[] = [];
        let queuedBytes = 0, metadata: {
            width: number;
            height: number;
            sourceWidth: number;
            sourceHeight: number;
        } | undefined;
        let frames = 0, statsAt = performance.now(), announced = false, callbackId = 0;
        const fail = (message: string) => { if (stopped || failed)
            return; failed = true; socket?.close(); callbacks.current.onClosed(message); };
        const pump = () => {
            if (stopped || failed || !source || source.updating)
                return;
            try {
                if (video.currentTime > 3 && source.buffered.length && source.buffered.start(0) < video.currentTime - 3) {
                    source.remove(0, video.currentTime - 2);
                    return;
                }
                const next = queue.shift();
                if (next) {
                    queuedBytes -= next.byteLength;
                    source.appendBuffer(next);
                }
            }
            catch {
                fail(text.screenVideoFailed);
            }
        };
        const onFrame = (_now: number, info: VideoFrameCallbackMetadata) => {
            if (stopped || failed)
                return;
            if (metadata) {
                if (!announced) {
                    announced = true;
                    frames = info.presentedFrames;
                    statsAt = performance.now();
                    callbacks.current.onReady(metadata.sourceWidth, metadata.sourceHeight);
                }
                const now = performance.now();
                if (now - statsAt >= 1000) {
                    const lag = video.buffered.length ? Math.max(0, video.buffered.end(video.buffered.length - 1) - info.mediaTime) : 0;
                    setStats(`${video.videoWidth}×${video.videoHeight} · ${((info.presentedFrames-frames) * 1000 / (now - statsAt)).toFixed(1)} ${text.screenPresentedFPS} · ${Math.round(lag * 1000)} ms ${text.screenVideoBuffer} · NVENC / TCP`);
                    frames = info.presentedFrames;
                    statsAt = now;
                }
            }
            callbackId = video.requestVideoFrameCallback(onFrame);
        };
        const onVideoError = () => fail(text.screenVideoFailed);
        video.addEventListener("error", onVideoError);
        video.src = url;
        callbackId = video.requestVideoFrameCallback(onFrame);
        // Let a replaced session finish cancelling its encoder before requesting another.
        const timer = setTimeout(() => {
            if (stopped)
                return;
            const endpoint = new URL(`/api/v1/m/${encodeURIComponent(machine)}/screen/video/ws`, location.href);
            endpoint.protocol = location.protocol === "https:" ? "wss:" : "ws:";
            for (const [key, value] of Object.entries(profile))
                endpoint.searchParams.set(key, String(value));
            if (display)
                endpoint.searchParams.set("display", String(display));
            socket = new WebSocket(endpoint);
            socket.binaryType = "arraybuffer";
            socket.onmessage = (event: MessageEvent<unknown>) => {
                if (stopped || failed)
                    return;
                if (typeof event.data === "string") {
                    try {
                        const m = JSON.parse(event.data);
                        if(m.type==="video_error"&&typeof m.message==="string"){fail(m.message);return;}
                        if(metadata)throw new Error("duplicate video metadata");
                        if (m.type !== "video" || m.version !== 1 || !MediaSource.isTypeSupported(m.mime) || ![m.width, m.height, m.sourceWidth, m.sourceHeight].every((n: unknown) => typeof n === "number" && Number.isInteger(n) && n > 0 && n <= 32768))
                            throw new Error();
                        metadata = m;
                        setSize({ width: m.sourceWidth, height: m.sourceHeight });
                        const open = () => { if (stopped || failed)
                            return; try {
                            source = media.addSourceBuffer(m.mime);
                            source.addEventListener("updateend", () => { pump(); if (video.buffered.length) {
                                const end = video.buffered.end(video.buffered.length - 1);
                                if (end - video.currentTime > 0.4)
                                    video.currentTime = Math.max(0, end - 0.1);
                                void video.play().catch(() => fail(text.screenVideoFailed));
                            } });
                            source.addEventListener("error", () => fail(text.screenVideoFailed));
                            pump();
                        }
                        catch {
                            fail(text.screenVideoUnsupported);
                        } };
                        if (media.readyState === "open")
                            open();
                        else
                            media.addEventListener("sourceopen", open, { once: true });
                    }
                    catch {
                        fail(text.screenVideoUnsupported);
                    }
                }
                else if (event.data instanceof ArrayBuffer) {
                    if (!metadata || queuedBytes + event.data.byteLength > 8 * 1024 * 1024) {
                        fail(text.screenVideoBehind);
                        return;
                    }
                    queue.push(event.data);
                    queuedBytes += event.data.byteLength;
                    pump();
                }
            };
            socket.onclose = () => fail(text.screenVideoFailed);
            socket.onerror = () => fail(text.screenVideoFailed);
        }, 250);
        return () => { stopped = true; clearTimeout(timer); socket?.close(); video.cancelVideoFrameCallback(callbackId); video.removeEventListener("error", onVideoError); video.pause(); video.removeAttribute("src"); video.load(); URL.revokeObjectURL(url); queue.length = 0; };
    }, [machine, profile.width, profile.height, profile.fps, display, generation, videoRef]);
    return <><video ref={videoRef} autoPlay muted playsInline aria-label={text.screenView} style={original && size ? { width: size.width, height: size.height } : undefined}/><span className="screen-video-stats" role="status">{stats || text.screenVideoStarting}</span></>;
}
