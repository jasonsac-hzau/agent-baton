const TOKEN_KEY = 'baton-token';

export function token() {
  return sessionStorage.getItem(TOKEN_KEY) || '';
}

export function captureToken() {
  const param = new URLSearchParams(location.search).get('token');
  if (param) sessionStorage.setItem(TOKEN_KEY, param);
}

async function request(path: string, options: RequestInit = {}) {
  const res = await fetch(path, {
    ...options,
    headers: { Authorization: `Bearer ${token()}`, ...((options.headers as Record<string, string> | undefined) || {}) },
  });
  // 先取文本再解析：非 JSON（多半是页面没连到 sidecar，拿到了 HTML 兜底页）时
  // 保留原文长度供调用方判断，不要让 null 静默流到业务层炸成 TypeError
  const raw = await res.text();
  let data: any = null;
  try {
    data = raw.length > 0 ? JSON.parse(raw) : null;
  } catch {
    data = null;
  }
  return { res, data, raw };
}

export function getJson(path: string) {
  return request(path);
}

export function postJson(path: string, body: unknown) {
  return request(path, {
    method: 'POST',
    headers: { 'Content-Type': 'application/json' },
    body: JSON.stringify(body),
  });
}
