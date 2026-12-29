import assert from 'node:assert/strict';
import test from 'node:test';
import { draftAfter, everyNote, hostProblem, newest, problem, size, when, words } from '../src/view.js';

const off = { keep: 'off', pool: '', every: 15, cap: 200, starts: 10, send: false, host: '', port: 514, proto: 'udp' };

test('both off can be saved', () => {
  assert.equal(problem(off), '');
  assert.ok(words(off).includes('keep=off') && words(off).includes('send=off'));
});

test('refusals', () => {
  assert.match(problem({ ...off, keep: 'pool' }), /pool/);
  assert.match(problem({ ...off, keep: 'stick', cap: 500 }), /1 to 100/);
  assert.match(problem({ ...off, send: true }), /other machine/);
  assert.match(problem({ ...off, send: true, host: 'a b' }), /host name/);
  assert.match(problem({ ...off, send: true, host: 'logs.lan', port: 0 }), /port/);
  assert.equal(hostProblem('2001:db8::1'), '');
});

test('a part that is off sends values the program takes', () => {
  const w = words({ ...off, cap: '', host: 'not a host' });
  assert.ok(w.includes('cap=200') && w.includes('host='));
});

test('words for people', () => {
  assert.match(everyNote('pool', 15), /15 min.*not sleep/);
  assert.match(everyNote('stick', 360), /6 h.*flash/);
  assert.match(everyNote('pool', 0), /crash/);
  assert.equal(size(2048), '2 kB');
  assert.equal(when('0001-01-01T00:00:00Z'), 'unknown');
});

test('a status that arrives late does not undo what was typed', () => {
  const read = words(off);
  const typed = { ...off, keep: 'stick', every: 360, cap: 20, starts: 5 };
  assert.equal(draftAfter(typed, read, off), typed);
  assert.deepEqual(draftAfter({ ...off }, read, { ...off, port: 601 }), { ...off, port: 601 });
  assert.equal(draftAfter(null, null, off).keep, 'off');
});

test('only the read asked last counts', () => {
  const reading = newest();
  const first = reading();
  const second = reading();
  assert.equal(first(), false);
  assert.equal(second(), true);
});

test('a port that is not used is neither checked nor sent', () => {
  const typed = { ...off, port: '' };
  assert.equal(problem(typed), '');
  assert.ok(words(typed).includes('port=514'));
  assert.ok(words({ ...off, port: 601 }).includes('port=601'));
  assert.match(problem({ ...typed, send: true, host: 'logs.lan' }), /port/);
});
