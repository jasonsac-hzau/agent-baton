const TOKEN_KEY = 'baton-token';

export function token() {
  return sessionStorage.getItem(TOKEN_KEY) || '';
}

export function captureToken() {
  const param = new URLSearchParams(location.search).get('token');
  if (param) sessionStorage.setItem(TOKEN_KEY, param);
}

async function request(path, options = {}) {
  const res = await fetch(path, {
    ...options,
    headers: { Authorization: `Bearer ${token()}`, ...(options.headers || {}) },
  });
  const data = await res.json().catch(() => null);
  return { res, data };
}

export function getJson(path) {
  return request(path);
}

export function postJson(path, body) {
  return request(path, {
    method: 'POST',
    headers: { 'Content-Type': 'application/json' },
    body: JSON.stringify(body),
  });
}
