export type ListEnvelope<T> = T[] | { items?: T[] }

/** Accept both legacy flat lists and V2.1 `{items}` envelopes without leaking the transport shape into views. */
export function unwrapItems<T>(payload: ListEnvelope<T>): T[] {
  return Array.isArray(payload) ? payload : (payload.items ?? [])
}
