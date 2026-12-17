const assert = require('node:assert/strict');
const test = require('node:test');
const { greet } = require('../src/greeting.js');
const { respond } = require('../src/server.js');

test('greetings', () => {
  assert.equal(greet(), 'Hello, world!');
  assert.equal(greet(' Ada '), 'Hello, Ada!');
  assert.equal(greet('  '), 'Hello, world!');
});

test('routes', () => {
  assert.deepEqual(respond('/'), { status: 200, body: 'Hello, world!' });
  assert.deepEqual(respond('/health'), { status: 200, body: 'ok' });
  assert.deepEqual(respond('/missing'), { status: 404, body: 'not found' });
});
