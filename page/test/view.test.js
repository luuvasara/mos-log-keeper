import assert from 'node:assert/strict';
import test from 'node:test';
import { everyNote, hostProblem, problem, size, when, words } from '../src/view.js';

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
  assert.match(problem({ ...off, port: 0 }), /port/);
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
