// Tests for the Connect view's generated client settings.
// Run with: npm test --prefix frontend

import assert from 'node:assert/strict';
import { execFileSync } from 'node:child_process';
import { readFileSync } from 'node:fs';
import { dirname, join } from 'node:path';
import { test } from 'node:test';
import { fileURLToPath } from 'node:url';
import vm from 'node:vm';

// connect.js is a plain browser script, so it is evaluated here and its
// top-level names are read back out.
const source = readFileSync(join(dirname(fileURLToPath(import.meta.url)), '..', 'src', 'static', 'connect.js'), 'utf8');
const { CONNECT_CLIENTS, CONNECT_PLACEHOLDER_KEY, CONNECT_PLACEHOLDER_MODEL, CONNECT_KEY_ENV, connectGuide } = vm.runInNewContext(
  `${source}\n({ CONNECT_CLIENTS, CONNECT_PLACEHOLDER_KEY, CONNECT_PLACEHOLDER_MODEL, CONNECT_KEY_ENV, connectGuide });`
);

const base = {
  origin: 'https://gateway.example.com',
  key: 'pgw-sk-test-0123456789',
  model: 'coding/default',
  models: [
    { route: 'coding/default', name: 'Default coding model' },
    { route: 'local-ollama/qwen3:4b', name: 'local-ollama/qwen3:4b' }
  ],
  shell: 'posix'
};

// A value chosen to break naive quoting in a shell, JSON, TOML, or source code.
const awkward = 'it\'s "quoted" $HOME `date` \\ end';

function step(guide, title) {
  const found = guide.steps.find((s) => s.title.includes(title));
  assert.ok(found, `no step titled like "${title}"; have: ${guide.steps.map((s) => s.title).join(' | ')}`);
  return found;
}

// sh runs a POSIX shell script and returns what it prints.
function sh(script) {
  return execFileSync('sh', ['-c', script], { encoding: 'utf8' });
}

const posixOnly = { skip: process.platform === 'win32' ? 'needs a POSIX shell' : false };

test('every client has a complete guide in both command formats', () => {
  assert.ok(CONNECT_CLIENTS.length >= 6);
  const ids = new Set();
  for (const client of CONNECT_CLIENTS) {
    assert.ok(!ids.has(client.id), `duplicate client id ${client.id}`);
    ids.add(client.id);
    for (const shell of ['posix', 'powershell']) {
      const guide = connectGuide(client.id, { ...base, shell });
      assert.ok(guide.surface, `${client.id}: surface`);
      assert.ok(guide.steps.length > 0, `${client.id}: steps`);
      assert.ok(Array.isArray(guide.notes), `${client.id}: notes`);
      for (const s of guide.steps) {
        assert.ok(s.title, `${client.id}: step title`);
        assert.ok(s.code || s.fields, `${client.id}: step "${s.title}" has nothing to copy`);
      }
      const text = JSON.stringify(guide);
      assert.ok(!text.includes('undefined'), `${client.id}: output mentions undefined`);
      assert.ok(text.includes('https://gateway.example.com'), `${client.id}: gateway address missing`);
      assert.ok(text.includes('coding/default'), `${client.id}: model missing`);
    }
  }
});

test('placeholders stand in for a missing key and model', () => {
  for (const client of CONNECT_CLIENTS) {
    const text = JSON.stringify(connectGuide(client.id, { origin: base.origin, key: '', model: '', models: [], shell: 'posix' }));
    assert.ok(text.includes(CONNECT_PLACEHOLDER_MODEL), `${client.id}: model placeholder`);
    assert.ok(text.includes(CONNECT_PLACEHOLDER_KEY), `${client.id}: key placeholder`);
    assert.ok(!text.includes('undefined'), `${client.id}: output mentions undefined`);
  }
});

test('Claude Code settings are valid JSON and point at the Anthropic-compatible API', () => {
  const guide = connectGuide('claude-code', { ...base, key: awkward, model: awkward });
  const settings = JSON.parse(step(guide, 'settings').code);
  assert.equal(settings.env.ANTHROPIC_BASE_URL, 'https://gateway.example.com/anthropic');
  assert.equal(settings.env.ANTHROPIC_AUTH_TOKEN, awkward);
  assert.equal(settings.env.ANTHROPIC_MODEL, awkward);
});

test('Claude Code one-off commands survive a POSIX shell', posixOnly, () => {
  const guide = connectGuide('claude-code', { ...base, key: awkward, model: awkward });
  const commands = step(guide, 'once').code.split('\n').filter((line) => line.startsWith('export ')).join('\n');
  const printed = sh(`${commands}\nprintf '%s\\n%s\\n%s' "$ANTHROPIC_BASE_URL" "$ANTHROPIC_AUTH_TOKEN" "$ANTHROPIC_MODEL"`);
  assert.equal(printed, ['https://gateway.example.com/anthropic', awkward, awkward].join('\n'));
});

test('the key step sets the key variable in a POSIX shell', posixOnly, () => {
  const guide = connectGuide('codex', { ...base, key: awkward });
  const printed = sh(`${guide.steps[0].code}\nprintf '%s' "$${CONNECT_KEY_ENV}"`);
  assert.equal(printed, awkward);
});

test('PowerShell commands double single quotes', () => {
  const guide = connectGuide('codex', { ...base, key: "it's", shell: 'powershell' });
  assert.ok(guide.steps[0].code.startsWith(`$env:${CONNECT_KEY_ENV} = 'it''s'`), guide.steps[0].code);
  assert.ok(step(guide, 'Codex configuration').where.startsWith('$HOME\\.codex\\'));
});

test('Codex configuration quotes its values and keeps the key out of the file', () => {
  const guide = connectGuide('codex', { ...base, model: awkward });
  const config = step(guide, 'Codex configuration').code;
  const value = (name) => {
    const line = config.split('\n').find((l) => l.startsWith(`${name} = `));
    assert.ok(line, `no ${name} line`);
    // TOML basic strings use the same escapes as JSON for these values.
    return JSON.parse(line.slice(name.length + 3));
  };
  assert.equal(value('model'), awkward);
  assert.equal(value('base_url'), 'https://gateway.example.com/v1');
  assert.equal(value('env_key'), CONNECT_KEY_ENV);
  assert.ok(!config.includes(base.key), 'the API key must not be written into config.toml');
  // Top-level keys must come before the first table, or TOML assigns them to it.
  assert.ok(config.indexOf('model_provider = ') < config.indexOf('[model_providers.'));
});

test('OpenCode configurations list every allowed route and read the key from the environment', () => {
  const guide = connectGuide('opencode', base);
  const routes = ['coding/default', 'local-ollama/qwen3:4b'];

  const current = JSON.parse(step(guide, 'OpenCode 2').code);
  const provider = current.providers['phlox-gw'];
  assert.equal(provider.package, '@opencode/ai/providers/openai-compatible');
  assert.equal(provider.settings.baseURL, 'https://gateway.example.com/v1');
  assert.deepEqual(provider.env, [CONNECT_KEY_ENV]);
  assert.deepEqual(Object.keys(provider.models), routes);
  assert.equal(current.model, 'phlox-gw/coding/default');
  assert.equal(current.provider, undefined, 'the OpenCode 2 form must not use the OpenCode 1 key');

  const legacy = JSON.parse(step(guide, 'OpenCode 1').code);
  const legacyProvider = legacy.provider['phlox-gw'];
  assert.equal(legacyProvider.npm, '@ai-sdk/openai-compatible');
  assert.equal(legacyProvider.options.baseURL, 'https://gateway.example.com/v1');
  assert.equal(legacyProvider.options.apiKey, `{env:${CONNECT_KEY_ENV}}`);
  assert.deepEqual(Object.keys(legacyProvider.models), routes);
  assert.equal(legacy.model, 'phlox-gw/coding/default');
  // OpenCode 1 rejects a configuration that contains the OpenCode 2 key.
  assert.equal(legacy.providers, undefined);

  for (const s of guide.steps.slice(1)) assert.ok(!(s.code || '').includes(base.key), `key in step "${s.title}"`);
});

test('the route\'s context window is filled in where a client can use it', () => {
  const known = { ...base, contextWindow: 128000 };
  assert.equal(JSON.parse(connectGuide('claude-code', known).steps[0].code).env.CLAUDE_CODE_MAX_CONTEXT_TOKENS, '128000');
  assert.ok(step(connectGuide('codex', known), 'Codex configuration').code.includes('\nmodel_context_window = 128000\n'));
  assert.ok(JSON.stringify(connectGuide('cline', known).notes).includes('128000'));

  assert.equal(JSON.parse(connectGuide('claude-code', base).steps[0].code).env.CLAUDE_CODE_MAX_CONTEXT_TOKENS, undefined);
  assert.ok(!step(connectGuide('codex', base), 'Codex configuration').code.includes('model_context_window'));
  for (const bad of [-1, 'abc', null, 0]) {
    assert.ok(!step(connectGuide('codex', { ...base, contextWindow: bad }), 'Codex configuration').code.includes('model_context_window'));
  }
});

test('the Aider command passes its arguments intact through a POSIX shell', posixOnly, () => {
  const guide = connectGuide('aider', { ...base, model: awkward });
  const command = step(guide, 'Start Aider').code;
  // Run the command with "aider" replaced by a function that prints its arguments.
  const printed = sh(`aider() { printf '%s\\n' "$@"; }\n${CONNECT_KEY_ENV}='the-key'\n${command}`);
  assert.deepEqual(printed.trimEnd().split('\n'), [
    '--openai-api-base',
    'https://gateway.example.com/v1',
    '--openai-api-key',
    'the-key',
    '--model',
    `openai/${awkward}`,
    '--weak-model',
    `openai/${awkward}`
  ]);
});

test('Continue configuration quotes its values', () => {
  const guide = connectGuide('continue', { ...base, key: awkward, model: awkward });
  const config = step(guide, 'Continue configuration').code;
  const value = (name) => {
    const line = config.split('\n').find((l) => l.trim().startsWith(`${name}: `));
    assert.ok(line, `no ${name} line`);
    // YAML double-quoted scalars use the same escapes as JSON for these values.
    return JSON.parse(line.trim().slice(name.length + 2));
  };
  assert.equal(value('model'), awkward);
  assert.equal(value('apiKey'), awkward);
  assert.equal(value('apiBase'), 'https://gateway.example.com/v1');
  assert.ok(config.includes('provider: openai'));
});

test('Cline fields give the OpenAI-compatible address', () => {
  const fields = Object.fromEntries(connectGuide('cline', base).steps[0].fields);
  assert.equal(fields['API Provider'], 'OpenAI Compatible');
  assert.equal(fields['Base URL'], 'https://gateway.example.com/v1');
  assert.equal(fields['API Key'], base.key);
  assert.equal(fields['Model ID'], 'coding/default');
});

test('SDK examples take the key from the environment, not the source', () => {
  for (const id of ['openai-python', 'openai-node', 'anthropic-python', 'anthropic-node']) {
    const guide = connectGuide(id, { ...base, model: awkward });
    const code = step(guide, 'Point the client').code;
    assert.ok(!code.includes(base.key), `${id}: key in source`);
    assert.ok(code.includes(CONNECT_KEY_ENV), `${id}: key variable`);
    assert.ok(code.includes(JSON.stringify(awkward)), `${id}: model is not quoted as a string literal`);
    const url = id.startsWith('openai') ? 'https://gateway.example.com/v1' : 'https://gateway.example.com/anthropic';
    assert.ok(code.includes(JSON.stringify(url)), `${id}: base URL`);
  }
});

test('curl request bodies reach curl as the intended JSON', posixOnly, () => {
  const guide = connectGuide('curl', { ...base, model: awkward });
  for (const title of ['OpenAI-compatible chat', 'Anthropic-compatible message']) {
    const code = step(guide, title).code;
    const dataLine = code.split('\n').find((line) => line.trim().startsWith('-d '));
    const printed = sh(`printf '%s' ${dataLine.trim().slice(3)}`);
    assert.equal(JSON.parse(printed).model, awkward, title);
    assert.ok(code.includes(`$${CONNECT_KEY_ENV}`), `${title}: key variable`);
    assert.ok(!code.includes(base.key), `${title}: key in command`);
  }
});

test('the generic guide gives both base URLs', () => {
  const guide = connectGuide('other', base);
  const values = guide.steps.flatMap((s) => s.fields.map(([, value]) => value));
  assert.ok(values.includes('https://gateway.example.com/v1'));
  assert.ok(values.includes('https://gateway.example.com/anthropic'));
  assert.ok(values.includes(base.key));
});
