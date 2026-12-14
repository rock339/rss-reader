const KEY = 'rss-reader-outbox-v1'

export function loadOutbox(storage = globalThis.localStorage) {
  try {
    const raw = storage?.getItem(KEY)
    if (!raw) return []
    const parsed = JSON.parse(raw)
    if (!Array.isArray(parsed)) return []
    return parsed.filter(op => op && op.id && op.article_id && op.patch)
  } catch {
    return []
  }
}

export function saveOutbox(queue, storage = globalThis.localStorage) {
  try {
    storage?.setItem(KEY, JSON.stringify(queue))
  } catch {
    // Quota or privacy mode: the in-memory queue still works this session.
  }
}

export function mutationId() {
  if (globalThis.crypto?.randomUUID) return globalThis.crypto.randomUUID()
  return `m-${Date.now()}-${Math.random().toString(16).slice(2)}`
}

// Coalesce only operations that have not started sending. A sending operation
// may already have been applied by the server, so reusing its mutation id would
// replay the old response instead of the new intent.
export function enqueue(queue, { article_id, patch, now = Date.now(), id = mutationId() }) {
  const kept = []
  let base = {}
  for (const op of queue) {
    if (op.article_id === article_id && op.state === 'pending') {
      base = { ...base, ...op.patch }
      continue
    }
    kept.push(op)
  }
  const op = {
    id,
    article_id,
    patch: { ...base, ...patch },
    created_at: now,
    attempts: 0,
    next_attempt_at: 0,
    state: 'pending',
    last_error: ''
  }
  kept.push(op)
  return { queue: sortQueue(kept), op }
}

export function sortQueue(queue) {
  return [...queue].sort((a, b) => {
    if (a.created_at !== b.created_at) return a.created_at - b.created_at
    return String(a.id).localeCompare(String(b.id))
  })
}

export function nextDue(queue, now = Date.now()) {
  return sortQueue(queue).find(op => op.state === 'pending' && op.next_attempt_at <= now) || null
}

export function markAck(queue, id) {
  return queue.filter(op => op.id !== id)
}

export function markRetry(queue, id, now = Date.now(), error = '') {
  return queue.map(op => {
    if (op.id !== id) return op
    const attempts = op.attempts + 1
    return {
      ...op,
      attempts,
      next_attempt_at: now + retryDelay(attempts),
      last_error: String(error)
    }
  })
}

export function retryDelay(attempts) {
  const base = 1000
  const delay = Math.min(base * 2 ** Math.max(0, attempts - 1), 300000)
  return delay
}

export function pendingCount(queue) {
  return queue.length
}

export const outboxStorageKey = KEY

// Replay due operations in order. A failure stops the replay (except for
// terminal 404/410/idempotency conflicts, which are dropped) so later
// operations cannot overtake an earlier intent.
export async function replay(queue, send, options = {}) {
  const now = options.now || Date.now
  const maxOps = options.maxOps || 100
  let current = sortQueue(queue)
  const acked = []
  const dropped = []
  for (let i = 0; i < maxOps; i++) {
    const op = nextDue(current, now())
    if (!op) break
    try {
      const result = await send(op)
      current = markAck(current, op.id)
      acked.push({ op, result })
      options.onAck?.(op, result)
    } catch (e) {
      if (e?.status === 401) break
      const terminal = e?.status === 400 || e?.status === 404 || e?.status === 410 || e?.status === 422 ||
        (e?.status === 409 && e?.code === 'idempotency_key_reused')
      if (terminal) {
        current = markAck(current, op.id)
        dropped.push({ op, error: e })
        options.onDrop?.(op, e)
        continue
      }
      current = markRetry(current, op.id, now(), e?.message || String(e))
      options.onRetry?.(op, e)
      break
    }
  }
  return { queue: current, acked, dropped }
}
