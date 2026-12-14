import test from 'node:test'
import assert from 'node:assert/strict'
import {
  enqueue,
  loadOutbox,
  markAck,
  markRetry,
  nextDue,
  pendingCount,
  replay,
  retryDelay,
  saveOutbox,
  sortQueue
} from './src/outbox.js'

function memoryStorage() {
  const map = new Map()
  return {
    getItem: k => (map.has(k) ? map.get(k) : null),
    setItem: (k, v) => map.set(k, v),
    removeItem: k => map.delete(k)
  }
}

test('coalesces pending ops for the same article and keeps the newest intent', () => {
  let q = []
  q = enqueue(q, { article_id: 'a1', patch: { is_read: true }, now: 1, id: 'm1' }).queue
  q = enqueue(q, { article_id: 'a1', patch: { is_starred: true }, now: 2, id: 'm2' }).queue
  assert.equal(q.length, 1)
  assert.deepEqual(q[0].patch, { is_read: true, is_starred: true })
  assert.equal(q[0].id, 'm2')
})

test('does not coalesce a sending operation', () => {
  const q = [{ id: 'm1', article_id: 'a1', patch: { is_read: true }, created_at: 1, attempts: 0, next_attempt_at: 0, state: 'sending' }]
  const out = enqueue(q, { article_id: 'a1', patch: { is_starred: true }, now: 2, id: 'm2' }).queue
  assert.equal(out.length, 2)
  assert.equal(out[1].id, 'm2')
})

test('orders by creation time and allows ack', () => {
  let q = []
  q = enqueue(q, { article_id: 'a2', patch: { is_read: true }, now: 20, id: 'b' }).queue
  q = enqueue(q, { article_id: 'a1', patch: { is_read: true }, now: 10, id: 'a' }).queue
  assert.deepEqual(sortQueue(q).map(x => x.id), ['a', 'b'])
  q = markAck(q, 'a')
  assert.equal(pendingCount(q), 1)
})

test('retry backs off and nextDue respects it', () => {
  let q = enqueue([], { article_id: 'a1', patch: { is_read: true }, now: 0, id: 'm1' }).queue
  q = markRetry(q, 'm1', 1000, 'network')
  assert.equal(nextDue(q, 1000), null)
  assert.ok(nextDue(q, 1000 + retryDelay(1)))
  assert.equal(q[0].attempts, 1)
  assert.equal(q[0].last_error, 'network')
})

test('persists and loads safely', () => {
  const storage = memoryStorage()
  const q = enqueue([], { article_id: 'a1', patch: { is_read: true }, now: 0, id: 'm1' }).queue
  saveOutbox(q, storage)
  const loaded = loadOutbox(storage)
  assert.equal(loaded.length, 1)
  assert.equal(loaded[0].id, 'm1')
})

test('replay stops on a retryable failure so later ops cannot overtake', async () => {
  let q = []
  q = enqueue(q, { article_id: 'a1', patch: { is_read: true }, now: 1, id: 'm1' }).queue
  q = enqueue(q, { article_id: 'a2', patch: { is_read: true }, now: 2, id: 'm2' }).queue
  const sent = []
  const r = await replay(q, async op => {
    sent.push(op.id)
    throw { status: 500, message: 'boom' }
  }, { now: () => 10 })
  assert.deepEqual(sent, ['m1'])
  assert.equal(r.queue.length, 2)
  assert.equal(r.queue[0].attempts, 1)
})

test('replay drops terminal 404 and continues', async () => {
  let q = []
  q = enqueue(q, { article_id: 'a1', patch: { is_read: true }, now: 1, id: 'm1' }).queue
  q = enqueue(q, { article_id: 'a2', patch: { is_read: true }, now: 2, id: 'm2' }).queue
  const r = await replay(q, async op => {
    if (op.id === 'm1') throw { status: 404, message: 'gone' }
    return { ok: true }
  }, { now: () => 10 })
  assert.equal(r.dropped.length, 1)
  assert.equal(r.acked.length, 1)
  assert.equal(r.queue.length, 0)
})

test('replay stops immediately on 401 and keeps the queue', async () => {
  const q = enqueue([], { article_id: 'a1', patch: { is_read: true }, now: 1, id: 'm1' }).queue
  const r = await replay(q, async () => { throw { status: 401, message: 'auth' } }, { now: () => 10 })
  assert.equal(r.queue.length, 1)
  assert.equal(r.acked.length, 0)
})
