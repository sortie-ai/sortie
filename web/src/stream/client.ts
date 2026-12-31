import { createStream } from "@/stream/core";

import type { StreamMessage, TabMessage } from "@/stream/core";

const WORKER_NAME = "sortie-change-stream";

interface Connection {
  disconnect(): void;
  show(dispatchId: string | null): void;
  start(): void;
  stop(): void;
}

function connectFallback(onMessage: (m: StreamMessage) => void, shown: string | null): Connection {
  let live = true;
  const stream = createStream((message) => {
    if (live) {
      onMessage(message);
    }
  });
  const show = (dispatchId: string | null) => {
    stream.watch(dispatchId === null ? [] : [dispatchId]);
    const held = dispatchId === null ? undefined : stream.snapshot(dispatchId);
    if (held !== undefined) {
      onMessage(held);
    }
  };
  show(shown);
  return {
    disconnect: () => {
      live = false;
    },
    show,
    start: () => stream.start(),
    stop: () => stream.stop(),
  };
}

function connectWorker(
  onMessage: (m: StreamMessage) => void,
  lastShown: () => string | null,
): Connection {
  const worker = new SharedWorker(new URL("./worker.ts", import.meta.url), {
    name: WORKER_NAME,
  });
  let fallback: Connection | undefined;
  let isStarted = false;
  const post = (message: TabMessage) => worker.port.postMessage(message);
  worker.port.onmessage = (event: MessageEvent<StreamMessage>) => onMessage(event.data);
  worker.onerror = () => {
    worker.port.close();
    if (fallback === undefined) {
      fallback = connectFallback(onMessage, lastShown());
      if (isStarted) {
        fallback.start();
      }
    }
  };
  worker.port.start();
  return {
    disconnect: () => {
      worker.port.onmessage = null;
      worker.port.close();
      fallback?.disconnect();
    },
    show: (dispatchId) => {
      if (fallback === undefined) {
        post({ kind: "show", dispatchId });
      } else {
        fallback.show(dispatchId);
      }
    },
    start: () => {
      isStarted = true;
      if (fallback === undefined) {
        post({ kind: "start" });
      } else {
        fallback.start();
      }
    },
    stop: () => {
      isStarted = false;
      if (fallback === undefined) {
        post({ kind: "stop" });
      } else {
        fallback.stop();
      }
    },
  };
}

/** Calls `onMessage` with `connecting` at once, then with every message. No stream opens until `start`. A shared worker holds the single connection of the browser; where one cannot be built the tab runs the stream itself. `show` names the run whose events the tab receives, or null for none. */
export function connectChangeStream(onMessage: (m: StreamMessage) => void): Connection {
  let shown: string | null = null;
  onMessage({ kind: "status", status: "connecting" });
  let connection: Connection;
  if (typeof SharedWorker !== "function") {
    connection = connectFallback(onMessage, shown);
  } else {
    try {
      connection = connectWorker(onMessage, () => shown);
    } catch {
      connection = connectFallback(onMessage, shown);
    }
  }
  return {
    disconnect: () => connection.disconnect(),
    start: () => connection.start(),
    stop: () => connection.stop(),
    show: (dispatchId) => {
      shown = dispatchId;
      connection.show(dispatchId);
    },
  };
}
