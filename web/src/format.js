export function fmtDateTime(value) {
  if (!value) return ''
  const d = new Date(value)
  if (Number.isNaN(d.getTime())) return ''
  return d.toLocaleString('zh-CN', { month: '2-digit', day: '2-digit', hour: '2-digit', minute: '2-digit' })
}

export function roleLabel(role) {
  return role === 'admin' ? '管理员' : '成员'
}

export function statusLabel(status) {
  if (status === 'active') return '正常'
  if (status === 'disabled') return '已停用'
  if (status === 'deleted') return '已删除'
  return status || ''
}
