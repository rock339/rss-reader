import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { mount, flushPromises } from '@vue/test-utils'
import App from './App.vue'

// Flow tests for first-run setup, registration, the account console and the
// admin console. fetch is mocked at the HTTP boundary.

const ADMIN = { id: 'u-admin', email: 'owner@example.com', role: 'admin', status: 'active' }
const MEMBER = { id: 'u-member', email: 'member@example.com', role: 'user', status: 'active' }

const json = (body, status = 200) => ({
  ok: status >= 200 && status < 300,
  status,
  statusText: '',
  json: async () => body
})

const empty = () => json({}, 204)

const problem = (status, code, detail = '') => json({ code, detail, title: 'Error' }, status)

function setupFetch(options = {}) {
  const state = {
    needsSetup: false,
    registration: false,
    siteName: 'RSS Reader',
    currentUser: null,
    users: [ADMIN, MEMBER],
    sessions: [
      { id: 's1', user_agent: 'iPhone', current: false, created_at: '2026-12-14T10:00:00Z', last_seen_at: '2026-12-14T10:00:00Z', expires_at: '2027-01-14T10:00:00Z' },
      { id: 's2', user_agent: 'Chrome', current: true, created_at: '2026-12-14T11:00:00Z', last_seen_at: '2026-12-14T11:00:00Z', expires_at: '2027-01-14T11:00:00Z' }
    ],
    tokens: [{ id: 't1', name: 'android', scopes: ['read'], created_at: '2026-12-14T09:00:00Z', last_used_at: null, expires_at: null }],
    audit: [
      { id: 'a1', action: 'user_create', target_type: 'user', target_id: 'u-member', detail: 'role=user', created_at: '2026-12-14T12:00:00Z' },
      { id: 'a2', action: 'settings_update', target_type: 'settings', detail: 'registration=true', created_at: '2026-12-14T11:00:00Z' }
    ],
    loginAudit: [{ id: 'l1', email: 'owner@example.com', success: true, reason: 'ok', created_at: '2026-12-14T10:00:00Z' }],
    calls: [],
    nextUsersCursor: ''
  }
  Object.assign(state, options)

  const page = (items, qs) => {
    if (!qs.get('cursor')) {
      state.nextUsersCursor = 'page-2'
      return { items: items.slice(0, 2), next_cursor: state.nextUsersCursor }
    }
    state.nextUsersCursor = ''
    return { items: items.slice(2), next_cursor: '' }
  }

  global.fetch = vi.fn(async (input, init = {}) => {
    const raw = String(input)
    const path = raw.replace('/api/v1', '')
    const method = (init.method || 'GET').toUpperCase()
    const [pathname, search = ''] = path.split('?')
    const qs = new URLSearchParams(search)
    state.calls.push({ method, pathname, body: init.body ? JSON.parse(init.body) : null })

    if (pathname === '/meta') {
      return json({
        needs_setup: state.needsSetup,
        site_name: state.siteName,
        registration: state.registration,
        features: { registration: state.registration }
      })
    }
    if (pathname === '/setup' && method === 'POST') {
      state.needsSetup = false
      state.currentUser = ADMIN
      return json({ user: ADMIN }, 201)
    }
    if (pathname === '/auth/register' && method === 'POST') {
      state.currentUser = MEMBER
      return json({ user: MEMBER }, 201)
    }
    if (pathname === '/auth/password-reset/request' && method === 'POST') {
      return json({ status: 'accepted' }, 202)
    }
    if (pathname === '/auth/password-reset' && method === 'POST') {
      return empty()
    }
    if (pathname === '/auth/login' && method === 'POST') {
      state.currentUser = state.needsSetup ? ADMIN : ADMIN
      return json({ user: ADMIN })
    }
    if (pathname === '/auth/logout' && method === 'POST') {
      state.currentUser = null
      return empty()
    }
    if (pathname === '/me') {
      return state.currentUser ? json(state.currentUser) : problem(401, 'unauthorized')
    }
    if (pathname === '/me/password' && method === 'POST') {
      return empty()
    }
    if (pathname === '/me/sessions' && method === 'GET') {
      return json({ items: state.sessions })
    }
    if (pathname === '/me/sessions' && method === 'DELETE') {
      return json({ revoked: 1 })
    }
    if (pathname.startsWith('/me/sessions/') && method === 'DELETE') {
      const id = pathname.split('/').pop()
      state.sessions = state.sessions.filter(s => s.id !== id)
      return empty()
    }
    if (pathname === '/me/tokens') {
      return json({ items: state.tokens })
    }
    if (pathname.startsWith('/auth/tokens/') && method === 'DELETE') {
      return empty()
    }
    if (pathname === '/folders') return json({ items: [] })
    if (pathname === '/subscriptions') return json({ items: [], total: 0 })
    if (pathname === '/articles') return json({ items: [], next_cursor: null, has_more: false, server_seq: 0 })

    if (pathname === '/admin/users' && method === 'GET') {
      const filtered = qs.get('q')
        ? state.users.filter(u => u.email.includes(qs.get('q')))
        : state.users
      return json(page(filtered, qs))
    }
    if (pathname === '/admin/users' && method === 'POST') {
      const body = JSON.parse(init.body)
      const created = { id: 'u-new', email: body.email, role: body.role, status: 'active' }
      state.users = [...state.users, created]
      return json(created, 201)
    }
    if (pathname.startsWith('/admin/users/') && method === 'PATCH') {
      const id = pathname.split('/').pop()
      const body = JSON.parse(init.body)
      state.users = state.users.map(u => (u.id === id ? { ...u, ...body } : u))
      return json(state.users.find(u => u.id === id))
    }
    if (pathname.startsWith('/admin/users/') && method === 'POST' && pathname.endsWith('/password-reset')) {
      const id = pathname.split('/')[3]
      return json({
        user_id: id,
        token: 'reset-token-1',
        expires_at: '2026-12-15T03:00:00Z',
        reset_url: '/reset?token=reset-token-1'
      }, 201)
    }
    if (pathname.startsWith('/admin/users/') && method === 'DELETE') {
      const id = pathname.split('/').pop()
      state.users = state.users.filter(u => u.id !== id)
      return empty()
    }
    if (pathname === '/admin/settings') {
      if (method === 'PATCH') {
        const body = JSON.parse(init.body)
        state.siteName = body.site_name ?? state.siteName
        state.registration = body.allow_registration ?? state.registration
      }
      return json({ site_name: state.siteName, allow_registration: state.registration })
    }
    if (pathname === '/admin/audit-log') return json({ items: state.audit, next_cursor: '' })
    if (pathname === '/admin/auth-audit') return json({ items: state.loginAudit, next_cursor: '' })

    return problem(404, 'not_found', `unexpected ${method} ${path}`)
  })

  return state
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

async function mountApp() {
  wrapper = mount(App, { attachTo: document.body })
  await flushPromises()
  return wrapper
}

async function fill(selector, values) {
  const inputs = wrapper.findAll(selector)
  for (let i = 0; i < values.length; i++) {
    await inputs[i].setValue(values[i])
  }
}

describe('首次启动引导', () => {
  it('无用户时展示创建管理员向导并完成初始化', async () => {
    const state = setupFetch({ needsSetup: true })
    await mountApp()

    expect(wrapper.text()).toContain('首次启动：创建管理员账户')

    await fill('.login-card input', ['Team Reader', 'owner@example.com', 'owner12345', 'owner12345'])
    await wrapper.find('.login-card').trigger('submit')
    await flushPromises()

    const setupCall = state.calls.find(c => c.pathname === '/setup')
    expect(setupCall).toBeTruthy()
    expect(setupCall.body.email).toBe('owner@example.com')
    expect(setupCall.body.site_name).toBe('Team Reader')
    expect(wrapper.text()).toContain('全部文章')
  })

  it('两次密码不一致时阻止提交', async () => {
    setupFetch({ needsSetup: true })
    await mountApp()

    await fill('.login-card input', ['', 'owner@example.com', 'owner12345', 'other12345'])
    await wrapper.find('.login-card').trigger('submit')
    await flushPromises()

    expect(wrapper.find('.error').text()).toContain('两次输入的密码不一致')
  })
})

describe('自助注册', () => {
  it('开启注册时从登录页进入注册并登录', async () => {
    const state = setupFetch({ registration: true })
    await mountApp()

    const registerButton = wrapper.findAll('button').find(b => b.text() === '创建账户')
    expect(registerButton).toBeTruthy()
    await registerButton.trigger('click')
    await flushPromises()

    await fill('.login-card input', ['member@example.com', 'member12345', 'member12345'])
    await wrapper.find('.login-card').trigger('submit')
    await flushPromises()

    const registerCall = state.calls.find(c => c.pathname === '/auth/register')
    expect(registerCall).toBeTruthy()
    expect(wrapper.text()).toContain('全部文章')
  })

  it('未开启注册时不显示创建账户入口', async () => {
    setupFetch({ registration: false })
    await mountApp()
    expect(wrapper.findAll('button').some(b => b.text() === '创建账户')).toBe(false)
  })
})

describe('账户页', () => {
  it('展示会话与令牌，并可改密、吊销其他会话', async () => {
    const state = setupFetch()
    state.currentUser = ADMIN
    await mountApp()

    const accountButton = wrapper.findAll('button').find(b => b.text() === '账户')
    await accountButton.trigger('click')
    await flushPromises()

    expect(wrapper.text()).toContain('iPhone')
    expect(wrapper.text()).toContain('android')
    expect(wrapper.text()).toContain('当前')

    const revoke = wrapper.findAll('button').find(b => b.text() === '吊销')
    await revoke.trigger('click')
    await flushPromises()
    expect(state.calls.some(c => c.method === 'DELETE' && c.pathname.startsWith('/me/sessions/'))).toBe(true)

    const passwordPanel = wrapper.findAll('.panel')[0]
    const inputs = passwordPanel.findAll('input[type="password"]')
    await inputs[0].setValue('admin12345')
    await inputs[1].setValue('newadmin12345')
    await inputs[2].setValue('newadmin12345')
    await passwordPanel.find('form').trigger('submit')
    await flushPromises()

    const change = state.calls.find(c => c.pathname === '/me/password')
    expect(change.body.current_password).toBe('admin12345')
    expect(change.body.new_password).toBe('newadmin12345')
    expect(wrapper.text()).toContain('密码已更新')
  })
})

describe('密码找回', () => {
  it('登录页可请求重置链接且响应不泄露账号是否存在', async () => {
    const state = setupFetch()
    await mountApp()

    const forgot = wrapper.findAll('button').find(b => b.text() === '忘记密码')
    expect(forgot).toBeTruthy()
    await forgot.trigger('click')
    await flushPromises()

    await wrapper.find('.login-card input[type="email"]').setValue('member@example.com')
    await wrapper.find('.login-card').trigger('submit')
    await flushPromises()

    const request = state.calls.find(c => c.pathname === '/auth/password-reset/request')
    expect(request.body.email).toBe('member@example.com')
    expect(wrapper.text()).toContain('如果该邮箱存在')
  })

  it('带 token 打开展示设置新密码并提交', async () => {
    const state = setupFetch()
    window.history.replaceState({}, '', '/?token=reset-token-1')
    await mountApp()

    expect(wrapper.text()).toContain('设置新密码')
    const inputs = wrapper.findAll('.login-card input[type="password"]')
    await inputs[0].setValue('brandnew12345')
    await inputs[1].setValue('brandnew12345')
    await wrapper.find('.login-card').trigger('submit')
    await flushPromises()

    const reset = state.calls.find(c => c.pathname === '/auth/password-reset')
    expect(reset.body.token).toBe('reset-token-1')
    expect(reset.body.new_password).toBe('brandnew12345')
    expect(wrapper.text()).toContain('密码已更新')
    window.history.replaceState({}, '', '/')
  })
})

describe('管理后台', () => {
  async function openAdmin(state) {
    state.currentUser = ADMIN
    await mountApp()
    const button = wrapper.findAll('button').find(b => b.text() === '管理')
    expect(button).toBeTruthy()
    await button.trigger('click')
    await flushPromises()
  }

  it('用户列表分页、搜索与状态切换', async () => {
    const state = setupFetch()
    await openAdmin(state)

    expect(wrapper.text()).toContain('owner@example.com')
    expect(wrapper.findAll('.table tbody tr').length).toBe(2)

    const more = wrapper.findAll('button').find(b => b.text() === '加载更多')
    expect(more).toBeTruthy()
    await more.trigger('click')
    await flushPromises()
    expect(state.calls.filter(c => c.pathname === '/admin/users').length).toBeGreaterThanOrEqual(2)

    const memberRow = wrapper.findAll('.table tbody tr').find(r => r.text().includes('member@example.com'))
    expect(memberRow).toBeTruthy()
    const disable = memberRow.findAll('button').find(b => b.text() === '停用')
    expect(disable).toBeTruthy()
    await disable.trigger('click')
    await flushPromises()
    expect(state.calls.some(c => c.method === 'PATCH' && c.pathname.startsWith('/admin/users/'))).toBe(true)
  })

  it('管理员可为用户生成一次性重置链接', async () => {
    const state = setupFetch()
    await openAdmin(state)

    const memberRow = wrapper.findAll('.table tbody tr').find(r => r.text().includes('member@example.com'))
    const reset = memberRow.findAll('button').find(b => b.text() === '重置密码')
    expect(reset).toBeTruthy()
    await reset.trigger('click')
    await flushPromises()

    expect(state.calls.some(c => c.method === 'POST' && c.pathname.endsWith('/password-reset'))).toBe(true)
    expect(wrapper.text()).toContain('一次性重置链接')
    expect(wrapper.find('.panel input[readonly]').element.value).toContain('reset-token-1')
  })

  it('创建设置与审计页面可加载', async () => {
    const state = setupFetch()
    await openAdmin(state)

    const emailInput = wrapper.find('.panel input[type="email"]')
    await emailInput.setValue('new@example.com')
    const passwordInput = wrapper.find('.panel input[type="password"]')
    await passwordInput.setValue('newuser12345')
    await wrapper.find('.panel form').trigger('submit')
    await flushPromises()
    const created = state.calls.find(c => c.method === 'POST' && c.pathname === '/admin/users')
    expect(created.body.email).toBe('new@example.com')

    const settingsTab = wrapper.findAll('.tabs button').find(b => b.text() === '设置')
    await settingsTab.trigger('click')
    await flushPromises()
    expect(state.calls.some(c => c.pathname === '/admin/settings' && c.method === 'GET')).toBe(true)

    const checkbox = wrapper.find('.panel input[type="checkbox"]')
    await checkbox.setValue(true)
    await wrapper.find('.panel form').trigger('submit')
    await flushPromises()
    const saved = state.calls.find(c => c.pathname === '/admin/settings' && c.method === 'PATCH')
    expect(saved.body.allow_registration).toBe(true)

    const auditTab = wrapper.findAll('.tabs button').find(b => b.text() === '审计')
    await auditTab.trigger('click')
    await flushPromises()
    expect(wrapper.text()).toContain('user_create')

    const loginAudit = wrapper.findAll('button').find(b => b.text() === '登录审计')
    await loginAudit.trigger('click')
    await flushPromises()
    expect(wrapper.text()).toContain('成功')
  })

  it('普通成员看不到管理入口', async () => {
    const state = setupFetch()
    state.currentUser = MEMBER
    await mountApp()
    expect(wrapper.findAll('button').some(b => b.text() === '管理')).toBe(false)
  })
})
