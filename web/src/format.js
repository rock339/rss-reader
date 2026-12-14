export function fmtDateTime(value) {
  if (!value) return ''
  const d = new Date(value)
  if (Number.isNaN(d.getTime())) return ''
  // The API serialises "no timestamp" as the zero time (year 1), so anything
  // implausibly old is treated as missing rather than rendered as 01/01 08:00.
  if (d.getFullYear() < 1900) return ''
  return d.toLocaleString('zh-CN', { month: '2-digit', day: '2-digit', hour: '2-digit', minute: '2-digit' })
}

// fmtArticleTime prefers the publish date and falls back to the fetch time for
// feeds that publish no date at all.
export function fmtArticleTime(published, fetched) {
  return fmtDateTime(published) || fmtDateTime(fetched)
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
