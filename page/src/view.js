// What the page says, apart from how it looks.
export function size(bytes) {
  if (bytes >= 1024 ** 2) return `${(bytes / 1024 ** 2).toFixed(1)} MB`;
  if (bytes >= 1024) return `${Math.round(bytes / 1024)} kB`;
  return `${bytes} bytes`;
}

export function when(iso) {
  const d = new Date(iso);
  return !iso || d.getFullYear() < 2000 ? 'unknown' : d.toLocaleString();
}

export const ENDED = {
  running: { text: 'Running now', color: 'info', icon: 'mdi-play-circle', reason: 'The start of the server that is running. It grows with each copy.' },
  clean: { text: 'Shut down cleanly', color: 'success', icon: 'mdi-check-circle', reason: 'The shutdown or restart got to its end, with every program stopped.' },
  began: { text: 'Shutdown began', color: 'warning', icon: 'mdi-alert',
    reason: 'A shutdown or restart was asked for, but its end was not seen: it hung, or power went during it.' },
  unclean: { text: 'Not shut down', color: 'error', icon: 'mdi-alert-circle',
    reason: 'No shutdown was seen: a crash, a power cut or a reset. Lines after the last copy are not here. Also shown for a start during which this plugin was removed.' },
};

export const EVERY = {
  pool: [[1, 'Every minute'], [5, 'Every 5 minutes'], [15, 'Every 15 minutes'], [60, 'Every hour'], [360, 'Every 6 hours'], [0, 'At start and shutdown only']],
  stick: [[60, 'Every hour'], [360, 'Every 6 hours'], [1440, 'Once a day'], [0, 'At start and shutdown only']],
};

// The usual values of each place, put in when the place is changed.
export const PLACE = {
  pool: { every: 15, cap: 200, starts: 10, least: 10, most: 10000 },
  stick: { every: 360, cap: 20, starts: 5, least: 1, most: 100 },
};

export function everyNote(keep, every) {
  if (every === 0) return 'Nothing is written while the server runs, so after a crash or a power cut only the lines from the start are there.';
  const lost = every === 1440 ? 'a day' : every >= 60 ? `${every / 60} h` : `${every} min`;
  if (keep === 'stick') return `A crash loses up to ${lost} of lines. Each copy wears the flash a little: that is why the stick has no shorter choice.`;
  return `A crash loses up to ${lost} of lines. Each copy with new lines writes to the pool: a hard disk set to spin down after longer than ${lost} will then not sleep. Nothing new, nothing written.`;
}

export function hostProblem(host) {
  const h = String(host || '').trim();
  if (!h) return 'Give the other machine, ex. logs.lan or 192.0.2.10.';
  if (!/^[A-Za-z0-9][A-Za-z0-9._-]*$/.test(h) && !/^[0-9A-Fa-f:.]+$/.test(h)) return 'A host name or an IP address only, ex. logs.lan.';
  return '';
}

const portOk = (p) => Number.isInteger(Number(p)) && p >= 1 && p <= 65535;

// Why these settings cannot be saved, or "". The program holds them to the same rules.
export function problem(s) {
  if (s.keep !== 'off') {
    const p = PLACE[s.keep];
    if (s.keep === 'pool' && !s.pool) return 'Choose a pool.';
    if (!Number.isInteger(Number(s.cap)) || s.cap < p.least || s.cap > p.most) return `The size cap must be ${p.least} to ${p.most} MB here.`;
    if (!Number.isInteger(Number(s.starts)) || s.starts < 1 || s.starts > 50) return 'Keep 1 to 50 starts.';
  }
  if (s.send) {
    const h = hostProblem(s.host);
    if (h) return h;
  }
  if (s.send && !portOk(s.port)) return 'The port is 1 to 65535.';
  return '';
}

// The words of a save. A setting of a part that is off keeps a value the program takes.
export function words(s) {
  const p = PLACE[s.keep];
  return [`keep=${s.keep}`, `pool=${s.pool || ''}`, `every=${p ? s.every : 15}`, `cap=${p ? s.cap : 200}`, `starts=${p ? s.starts : 10}`,
    `send=${s.send ? 'on' : 'off'}`, `host=${s.send || !hostProblem(s.host) ? String(s.host).trim() : ''}`, `port=${s.send || portOk(s.port) ? s.port : 514}`, `proto=${s.proto}`];
}

// The form after a new status: what the user has changed since "from" (the words
// that were saved or last read) stays, anything untouched takes the saved values.
export function draftAfter(draft, from, saved) {
  if (draft && from && JSON.stringify(words(draft)) !== JSON.stringify(from)) return draft;
  return { ...saved };
}

// Of several reads under way only the one asked last is used.
export function newest() {
  let asked = 0;
  return () => {
    const mine = ++asked;
    return () => mine === asked;
  };
}
