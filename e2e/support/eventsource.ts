export interface LitmusTestEventSourceController {
  readonly sources: Array<{
    readonly url: string
    readonly readyState: number
    readonly closed: boolean
  }>
  closeWithError(index?: number): void
  reconnectWithGap(payload: Record<string, unknown>, type?: string, index?: number): void
  emitNamed(type: string, payload: Record<string, unknown>, index?: number): void
}

declare global {
  interface Window {
    __litmusTestEventSource: LitmusTestEventSourceController
  }
}

// Serialized JavaScript is installed before application code, so no backend SSE connection is opened.
export const controllableEventSourceScript = String.raw`
(() => {
  class ControlledEventSource {
    static CONNECTING = 0;
    static OPEN = 1;
    static CLOSED = 2;

    constructor(url) {
      this.url = String(url);
      this.readyState = ControlledEventSource.OPEN;
      this.closed = false;
      this.onmessage = null;
      this.onerror = null;
      this.onopen = null;
      this.listeners = new Map();
      window.__litmusTestEventSource.sources.push(this);
    }

    addEventListener(type, listener) {
      const listeners = this.listeners.get(type) || [];
      listeners.push(listener);
      this.listeners.set(type, listeners);
    }

    removeEventListener(type, listener) {
      const listeners = this.listeners.get(type) || [];
      this.listeners.set(type, listeners.filter((candidate) => candidate !== listener));
    }

    dispatchEvent(event) {
      if (this.closed) return true;
      const listener = this['on' + event.type];
      if (typeof listener === 'function') listener.call(this, event);
      for (const candidate of this.listeners.get(event.type) || []) candidate.call(this, event);
      return true;
    }

    emitNamed(type, payload) {
      if (this.closed) return;
      const event = new MessageEvent(type, { data: JSON.stringify(payload) });
      if (type === 'message' && typeof this.onmessage === 'function') this.onmessage(event);
      for (const listener of this.listeners.get(type) || []) listener.call(this, event);
    }

    closeWithError() {
      if (this.closed) return;
      this.close();
      if (typeof this.onerror === 'function') this.onerror(new Event('error'));
      for (const listener of this.listeners.get('error') || []) listener.call(this, new Event('error'));
    }

    close() {
      this.closed = true;
      this.readyState = ControlledEventSource.CLOSED;
    }
  }

  window.__litmusTestEventSource = {
    sources: [],
    pick(index) {
      if (index !== undefined) return this.sources[index];
      for (let offset = this.sources.length - 1; offset >= 0; offset -= 1) {
        if (!this.sources[offset].closed) return this.sources[offset];
      }
      throw new Error('No open controlled EventSource');
    },
    closeWithError(index) {
      this.pick(index).closeWithError();
    },
    emitNamed(type, payload, index) {
      this.pick(index).emitNamed(type, payload);
    },
    reconnectWithGap(payload, type = 'assistant.message', index) {
      this.emitNamed(type, payload, index);
    },
  };
  window.EventSource = ControlledEventSource;
})();
`
