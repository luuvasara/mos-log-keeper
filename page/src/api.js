import config from '../plugin.config.js';

// The one call the page makes: MOS's own API with the signed-in admin's token.
export async function run(...args) {
  const res = await fetch('/api/v1/mos/plugins/query', {
    method: 'POST',
    headers: { Authorization: `Bearer ${localStorage.getItem('authToken')}`, 'Content-Type': 'application/json' },
    body: JSON.stringify({ command: `mos-${config.name}`, args, timeout: 60, parse_json: true }),
  });
  // MOS refuses some calls in plain text, ex. "Too many requests, please try again later."
  const body = await res.text();
  let answer;
  try {
    answer = JSON.parse(body);
  } catch {
    throw new Error(`MOS answered ${res.status}: ${body.trim().slice(0, 200) || res.statusText}`);
  }
  if (!res.ok) throw new Error(answer.error || res.statusText);
  if (answer.timed_out) throw new Error('No answer within 60 seconds.');
  const out = answer.output;
  if (out && typeof out === 'object') {
    if (out.error) throw new Error(out.error);
    return out;
  }
  throw new Error(String(out || 'The program gave no answer.').trim().slice(0, 500));
}
