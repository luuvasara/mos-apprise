// The calls the page makes. All of them are MOS's own API with the signed-in admin's token.
async function call(path, body) {
  const res = await fetch(`/api/v1${path}`, {
    method: body === undefined ? 'GET' : 'POST',
    headers: { Authorization: `Bearer ${localStorage.getItem('authToken')}`, 'Content-Type': 'application/json' },
    body: body === undefined ? undefined : JSON.stringify(body),
  });
  const data = await res.json();
  if (!res.ok) throw new Error(data.error || res.statusText);
  return data;
}

// Runs a command of mos-apprise and returns its JSON answer.
export async function run(...args) {
  const answer = await call('/mos/plugins/query', { command: 'mos-apprise', args, timeout: 60, parse_json: true });
  if (answer.timed_out) throw new Error('No answer within 60 seconds, the longest MOS waits.');
  let out = answer.output;
  if (out && typeof out === 'object') {
    if (out.error) throw new Error(out.error);
    return out;
  }
  throw new Error(String(out || 'The program gave no answer.').slice(0, 500));
}

// A destination holds secrets: it goes in a request body into a file in memory that only
// root can open, never onto a command line.
export async function save(destination) {
  const { file } = await run('prepare');
  await call('/mos/createfile', {
    path: file, content: JSON.stringify(destination), user: '0', group: '0', permissions: '600',
  });
  return run('apply', file);
}
