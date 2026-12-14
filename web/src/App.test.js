import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { mount, flushPromises } from '@vue/test-utils'
import App from './App.vue'
import { outboxStorageKey } from './outbox.js'

// Component-level tests for the Web client. fetch is mocked at the network
// boundary so the real App.vue state machine (login, cache, outbox) runs.

const USER = { id: 'u1', email: 'admin@example.com', role: 'admin', status: 'active' }

function article(id, title, patch = {}) {
  return {
    id,
    title,
    author: '作者',
    url: `https://example.com/${id}`,
    published_at: '2026-12-14T10:00:00Z',
    summary: '摘要',
    is_read: false,
    is_starred: false,
    state_version: 1,
    content_version: 1,
    has_assets: false,
    ...patch
  }
}

const json = (body, status = 200) => ({
  ok: status >= 200 && status < 300,
  status,
  statusText: '',
  json: async () => body
})

const problem = (status, code, detail = '') => json({ code, detail, title: 'Error' }, status)

function setupFetch(overrides = {}) {
  const state = {
    articles: [
      article('a1', '第一篇'),
      article('a2', '关于 Vue 的文章', { is_read: true })
    ],
    subs: [
      { id: 's1', title: 'Tech Feed', unread_count: 1, websub_status: '' },
      { id: 's2', title: 'Live Feed', unread_count: 0, websub_status: 'active' }
    ],
    folders: [],
    meUnauthorized: true,
    loginFails: false,
    failPatch: false,
    patchCalls: [],
    searchQueries: [],
    createdSubscriptions: []
  }

  global.fetch = vi.fn(async (input, init = {}) => {
    const raw = String(input)
    const path = raw.replace('/api/v1', '')
    const method = (init.method || 'GET').toUpperCase()
    const [pathname, search = ''] = path.split('?')

    if (pathname === '/auth/login' && method === 'POST') {
      if (state.loginFails) return problem(401, 'unauthorized', 'invalid email or password')
      return json({ user: USER })
    }
    if (pathname === '/me') {
      return state.meUnauthorized ? problem(401, 'unauthorized') : json(USER)
    }
    if (pathname === '/folders') return json({ items: state.folders })
    if (pathname === '/subscriptions' && method === 'GET') {
      return json({ items: state.subs, total: state.subs.length })
    }
    if (pathname === '/subscriptions' && method === 'POST') {
      const body = JSON.parse(init.body)
      state.createdSubscriptions.push(body.url)
      state.subs = [...state.subs, { id: 's3', title: 'New Feed', unread_count: 0, websub_status: '' }]
      return json({ id: 's3', url: body.url }, 201)
    }
    if (pathname === '/articles') {
      const params = new URLSearchParams(search)
      const q = params.get('q') || ''
      if (q) state.searchQueries.push(q)
      let items = state.articles
      if (params.get('state') === 'unread') items = items.filter(a => !a.is_read)
      if (params.get('state') === 'starred') items = items.filter(a => a.is_starred)
      if (q) items = items.filter(a => a.title.toLowerCase().includes(q.toLowerCase()))
      return json({ items, next_cursor: null, has_more: false, server_seq: 1 })
    }
    const stateMatch = pathname.match(/^\/articles\/([^/]+)\/state$/)
    if (stateMatch && method === 'PATCH') {
      if (state.failPatch) throw new TypeError('Failed to fetch')
      const body = JSON.parse(init.body)
      state.patchCalls.push({ id: stateMatch[1], body, headers: init.headers })
      const target = state.articles.find(a => a.id === stateMatch[1])
      if (!target) return problem(404, 'not_found', '文章不存在')
      if (body.is_read !== undefined) target.is_read = body.is_read
      if (body.is_starred !== undefined) target.is_starred = body.is_starred
      return json({
        article_id: target.id,
        is_read: target.is_read,
        is_starred: target.is_starred,
        version: 2,
        seq: 9
      })
    }
    const detailMatch = pathname.match(/^\/articles\/([^/]+)$/)
    if (detailMatch && method === 'GET') {
      const target = state.articles.find(a => a.id === detailMatch[1])
      if (!target) return problem(404, 'not_found', '文章不存在')
      return json({
        ...target,
        content_html: '<p>正文内容</p>',
        content_text: '正文内容',
        content_etag: 'etag-1',
        fulltext_status: 'feed'
      })
    }
    return problem(404, 'not_found', `unexpected ${method} ${path}`)
  })

  Object.assign(state, overrides)
  return state
}

async function mountApp() {
  const wrapper = mount(App, { attachTo: document.body })
  await flushPromises()
  return wrapper
}

async function login(wrapper) {
  const inputs = wrapper.findAll('.login-card input')
  await inputs[0].setValue('admin@example.com')
  await inputs[1].setValue('admin12345')
  await wrapper.find('form.login-card').trigger('submit')
  await flushPromises()
  return wrapper
}

let wrapper = null

beforeEach(() => {
  localStorage.clear()
  document.body.innerHTML = ''
})

afterEach(() => {
  wrapper?.unmount()
  wrapper = null
  vi.restoreAllMocks()
  delete global.fetch
})

describe('Web 登录', () => {
  it('提交邮箱密码后进入主界面并加载订阅', async () => {
    const state = setupFetch()
    wrapper = await mountApp()
    expect(wrapper.find('.login-card').exists()).toBe(true)

    await login(wrapper)

    expect(global.fetch).toHaveBeenCalledWith(
      '/api/v1/auth/login',
      expect.objectContaining({ method: 'POST' })
    )
    expect(wrapper.text()).toContain('全部文章')
    expect(wrapper.text()).toContain('Tech Feed')
    expect(wrapper.text()).toContain('实时')
    expect(state.patchCalls).toHaveLength(0)
  })

  it('登录失败时停留在登录页并展示错误', async () => {
    // 401 is intentionally mapped to the generic "请重新登录" copy by api();
    // that is the shipped behavior, so the test pins it instead of inlining
    // the server detail.
    setupFetch({ loginFails: true })
    wrapper = await mountApp()
    await login(wrapper)

    expect(wrapper.find('.login-card').exists()).toBe(true)
    expect(wrapper.find('.error').text()).toContain('请重新登录')
  })
})

describe('Web 订阅', () => {
  it('提交 URL 会调用订阅接口并刷新列表', async () => {
    const state = setupFetch()
    wrapper = await mountApp()
    await login(wrapper)

    await wrapper.find('form.add input').setValue('https://example.com/new.xml')
    await wrapper.find('form.add').trigger('submit')
    await flushPromises()
    // addFeed waits one poll interval before reloading the subscription list.
    await new Promise(resolve => setTimeout(resolve, 800))
    await flushPromises()

    expect(state.createdSubscriptions).toEqual(['https://example.com/new.xml'])
    expect(wrapper.find('form.add input').element.value).toBe('')
    expect(wrapper.text()).toContain('New Feed')
  })
})

describe('Web 文章已读', () => {
  it('打开文章会本地标记已读并 PATCH 回服务端', async () => {
    const state = setupFetch()
    wrapper = await mountApp()
    await login(wrapper)

    const first = wrapper.findAll('.item')[0]
    await first.trigger('click')
    await flushPromises()

    expect(state.patchCalls).toHaveLength(1)
    expect(state.patchCalls[0].body.is_read).toBe(true)
    expect(state.patchCalls[0].headers['Idempotency-Key']).toBeTruthy()
    expect(wrapper.find('.reader h2').text()).toBe('第一篇')
    expect(wrapper.findAll('.item')[0].classes()).not.toContain('unread')
  })
})

describe('Web 搜索', () => {
  it('输入 >=3 个字符时带上 q 参数请求服务端', async () => {
    const state = setupFetch()
    wrapper = await mountApp()
    await login(wrapper)

    await wrapper.find('input.search').setValue('Vue')
    await new Promise(resolve => setTimeout(resolve, 400))
    await flushPromises()

    expect(state.searchQueries).toContain('Vue')
    expect(wrapper.findAll('.item')).toHaveLength(1)
  })
})

describe('Web 时间展示', () => {
  it('缺少发布日期时回退到抓取时间，不显示 01/01', async () => {
    // The API serialises an unknown published_at as the zero time.
    setupFetch({
      articles: [
        article('z1', '无日期文章', {
          published_at: '0001-01-01T00:00:00Z',
          fetched_at: '2026-12-15T02:30:00Z'
        })
      ]
    })
    wrapper = await mountApp()
    await login(wrapper)

    const meta = wrapper.find('.item .item-meta').text()
    expect(meta).not.toContain('01/01')
    expect(meta).toContain('12/15')
  })
})

describe('Web 离线 outbox', () => {
  it('离线时写入本地队列，恢复网络后按序补传', async () => {
    const state = setupFetch({ failPatch: true })
    const online = vi.spyOn(navigator, 'onLine', 'get').mockReturnValue(false)
    wrapper = await mountApp()
    await login(wrapper)

    await wrapper.findAll('.item')[0].trigger('click')
    await flushPromises()

    const queued = JSON.parse(localStorage.getItem(outboxStorageKey) || '[]')
    expect(queued).toHaveLength(1)
    expect(queued[0].article_id).toBe('a1')
    expect(queued[0].patch).toEqual({ is_read: true })
    expect(wrapper.text()).toContain('1 待同步')
    expect(state.patchCalls).toHaveLength(0)

    // Network back: the queued mutation is replayed with its original id.
    state.failPatch = false
    online.mockReturnValue(true)
    window.dispatchEvent(new Event('online'))
    await flushPromises()

    expect(state.patchCalls).toHaveLength(1)
    expect(state.patchCalls[0].body.mutation_id).toBe(queued[0].id)
    expect(JSON.parse(localStorage.getItem(outboxStorageKey) || '[]')).toHaveLength(0)
    expect(wrapper.text()).not.toContain('待同步')
  })
})
