import assert from 'node:assert/strict';
import test from 'node:test';
import { run } from '../src/api.js';

const answers = (status, body) => {
  globalThis.localStorage = { getItem: () => 'token' };
  globalThis.fetch = async () => new Response(body, { status, statusText: 'x' });
};

test("MOS's refusal in plain text is said as it is", async () => {
  answers(429, 'Too many requests, please try again later.');
  await assert.rejects(run('status'), /429: Too many requests/);
  answers(200, 'Too many requests, please try again later.');
  await assert.rejects(run('status'), /Too many requests/);
});

test('an answer is taken, a refusal of the program is an error', async () => {
  answers(200, JSON.stringify({ output: { text: 'ok' } }));
  assert.equal((await run('copy')).text, 'ok');
  answers(200, JSON.stringify({ output: { error: 'no such pool' } }));
  await assert.rejects(run('save'), /no such pool/);
});
