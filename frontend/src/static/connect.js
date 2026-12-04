// Client setup guides for the dashboard's Connect view.
//
// Everything in this file is a pure function of the connection details, with
// no access to the page, so the generated settings can be tested outside a
// browser. See frontend/test/connect.test.mjs.

const CONNECT_PLACEHOLDER_KEY = 'pgw-sk-your-key';
const CONNECT_PLACEHOLDER_MODEL = 'your-model-route';
// The environment variable that file-based client settings read the key from,
// so that the key itself is not written into configuration files.
const CONNECT_KEY_ENV = 'PHLOX_GW_API_KEY';

const CONNECT_CLIENTS = [
  { id: 'claude-code', group: 'agent', label: 'Claude Code', summary: 'Anthropic Messages API' },
  { id: 'codex', group: 'agent', label: 'Codex CLI', summary: 'OpenAI Responses API' },
  { id: 'opencode', group: 'agent', label: 'OpenCode', summary: 'OpenAI chat completions' },
  { id: 'aider', group: 'agent', label: 'Aider', summary: 'OpenAI chat completions' },
  { id: 'cline', group: 'agent', label: 'Cline', summary: 'OpenAI chat completions' },
  { id: 'continue', group: 'agent', label: 'Continue', summary: 'OpenAI chat completions' },
  { id: 'openai-python', group: 'sdk', label: 'OpenAI SDK for Python', summary: 'openai package' },
  { id: 'openai-node', group: 'sdk', label: 'OpenAI SDK for Node.js', summary: 'openai package' },
  { id: 'anthropic-python', group: 'sdk', label: 'Anthropic SDK for Python', summary: 'anthropic package' },
  { id: 'anthropic-node', group: 'sdk', label: 'Anthropic SDK for TypeScript', summary: '@anthropic-ai/sdk package' },
  { id: 'curl', group: 'sdk', label: 'curl', summary: 'Plain HTTP requests' },
  { id: 'other', group: 'sdk', label: 'Any other tool', summary: 'Values to enter by hand' }
];

// connectShellQuote quotes a value for a POSIX shell.
function connectShellQuote(value) {
  return `'${String(value).replace(/'/g, `'\\''`)}'`;
}

// connectPowerShellQuote quotes a value as a PowerShell literal string.
function connectPowerShellQuote(value) {
  return `'${String(value).replace(/'/g, "''")}'`;
}

function connectQuote(value, shell) {
  return shell === 'powershell' ? connectPowerShellQuote(value) : connectShellQuote(value);
}

// connectEnvCommands returns one command per variable that sets it for the
// current terminal session.
function connectEnvCommands(vars, shell) {
  return Object.entries(vars)
    .map(([name, value]) => (shell === 'powershell' ? `$env:${name} = ${connectPowerShellQuote(value)}` : `export ${name}=${connectShellQuote(value)}`))
    .join('\n');
}

function connectHome(path, shell) {
  return shell === 'powershell' ? `$HOME\\${path.replace(/\//g, '\\')}` : `~/${path}`;
}

// connectKeyStep is the first step of every guide whose settings read the key
// from the environment.
function connectKeyStep(ctx) {
  const assign = connectEnvCommands({ [CONNECT_KEY_ENV]: ctx.key }, ctx.shell);
  if (ctx.shell === 'powershell') {
    return {
      title: 'Put your API key in an environment variable',
      text: 'The first line sets it for this terminal. The second keeps it for terminals you open later.',
      code: `${assign}\n[Environment]::SetEnvironmentVariable('${CONNECT_KEY_ENV}', $env:${CONNECT_KEY_ENV}, 'User')`
    };
  }
  return {
    title: 'Put your API key in an environment variable',
    text: 'This sets it for the current terminal. Add the same line to your shell profile, such as ~/.zshrc or ~/.bashrc, to keep it.',
    code: assign
  };
}

function connectJSON(value) {
  return JSON.stringify(value, null, 2);
}

// connectGuide returns the setup guide for one client:
//   surface: which gateway API the client talks to
//   steps:   [{ title, where?, text?, code?, fields? }]
//   notes:   things worth knowing that are not steps
function connectGuide(clientID, input) {
  const ctx = {
    origin: input.origin,
    key: input.key || CONNECT_PLACEHOLDER_KEY,
    model: input.model || CONNECT_PLACEHOLDER_MODEL,
    models: input.models && input.models.length ? input.models : [{ route: input.model || CONNECT_PLACEHOLDER_MODEL, name: input.model || CONNECT_PLACEHOLDER_MODEL }],
    // The selected route's context window in tokens, or 0 when the gateway
    // does not know it.
    contextWindow: Number(input.contextWindow) > 0 ? Math.floor(Number(input.contextWindow)) : 0,
    shell: input.shell === 'powershell' ? 'powershell' : 'posix'
  };
  ctx.openai = `${ctx.origin}/v1`;
  ctx.anthropic = `${ctx.origin}/anthropic`;
  const builder = CONNECT_GUIDES[clientID] || CONNECT_GUIDES.other;
  return builder(ctx);
}

const CONNECT_GUIDES = {
  'claude-code': (ctx) => {
    const env = {
      ANTHROPIC_BASE_URL: ctx.anthropic,
      ANTHROPIC_AUTH_TOKEN: ctx.key,
      ANTHROPIC_MODEL: ctx.model,
      ANTHROPIC_DEFAULT_OPUS_MODEL: ctx.model,
      ANTHROPIC_DEFAULT_SONNET_MODEL: ctx.model,
      ANTHROPIC_DEFAULT_HAIKU_MODEL: ctx.model
    };
    // Claude Code cannot look up the window of a route name it does not
    // recognize, so it is told when the gateway knows it.
    if (ctx.contextWindow) env.CLAUDE_CODE_MAX_CONTEXT_TOKENS = String(ctx.contextWindow);
    return {
      surface: 'Uses the Anthropic-compatible API',
      steps: [
        {
          title: 'Add the gateway to your Claude Code settings',
          where: connectHome('.claude/settings.json', ctx.shell),
          text: 'Create the file if it does not exist. If it already has an "env" section, add these entries to it.',
          code: connectJSON({ env })
        },
        {
          title: 'Start Claude Code',
          code: 'claude'
        },
        {
          title: 'Or try it once without changing your settings',
          text: 'These variables apply only to the terminal you run them in.',
          code: `${connectEnvCommands(env, ctx.shell)}\nclaude`
        }
      ],
      notes: [
        'Claude Code sends every request, including background tasks, to the selected route. To use a cheaper route for background tasks, change ANTHROPIC_DEFAULT_HAIKU_MODEL.',
        ctx.contextWindow
          ? 'CLAUDE_CODE_MAX_CONTEXT_TOKENS is this route\'s context window as configured on the gateway. Claude Code uses it to decide when to compact a long conversation.'
          : 'The gateway has no context window on record for this route, so Claude Code assumes a very large one. If the model\'s window is smaller, add CLAUDE_CODE_MAX_CONTEXT_TOKENS with its size in tokens.',
        'The gateway key takes precedence over a saved Claude account sign-in. Run /status inside Claude Code to confirm which address and credential it is using.',
        'Values in settings.json take precedence over variables set in the terminal.',
        'Routes on providers that do not speak the Anthropic protocol work too: the gateway translates requests, streaming, and tool calls.'
      ]
    };
  },

  codex: (ctx) => ({
    surface: 'Uses the OpenAI-compatible Responses API',
    steps: [
      connectKeyStep(ctx),
      {
        title: 'Add the gateway to your Codex configuration',
        where: connectHome('.codex/config.toml', ctx.shell),
        text: 'Put the lines above [model_providers.phlox-gw] at the top of the file, before any [section], replacing existing lines that set the same keys.',
        code: [
          `model = ${JSON.stringify(ctx.model)}`,
          'model_provider = "phlox-gw"',
          ...(ctx.contextWindow ? [`model_context_window = ${ctx.contextWindow}`] : []),
          '',
          '[model_providers.phlox-gw]',
          'name = "Phlox-GW"',
          `base_url = ${JSON.stringify(ctx.openai)}`,
          `env_key = "${CONNECT_KEY_ENV}"`,
          'wire_api = "responses"'
        ].join('\n')
      },
      {
        title: 'Start Codex',
        code: 'codex'
      }
    ],
    notes: [
      'Codex calls POST /v1/responses. The gateway translates it for every provider type, so any route can be used.',
      'Codex warns that it has no model metadata for the route and uses fallback settings. That is expected for a route name it does not know.',
      'The gateway does not store conversations. Codex sends the full conversation on each request, which is what it does by default with a custom provider.'
    ]
  }),

  opencode: (ctx) => {
    const models = {};
    ctx.models.forEach((m) => {
      models[m.route] = { name: m.name };
    });
    const where = `${connectHome('.config/opencode/opencode.json', ctx.shell)}, or opencode.json in a project`;
    return {
      surface: 'Uses the OpenAI-compatible chat completions API',
      steps: [
        connectKeyStep(ctx),
        {
          title: 'Check which OpenCode you have',
          text: 'The provider settings changed between OpenCode 1 and OpenCode 2. Use the step below that matches the first number printed.',
          code: 'opencode --version'
        },
        {
          title: 'OpenCode 2: add the gateway as a provider',
          where,
          text: 'Create the file if it does not exist. If it already has a "providers" section, add the "phlox-gw" entry to it. Every route you may call is listed, so you can switch between them inside OpenCode.',
          code: connectJSON({
            $schema: 'https://opencode.ai/config.json',
            model: `phlox-gw/${ctx.model}`,
            providers: {
              'phlox-gw': {
                name: 'Phlox-GW',
                env: [CONNECT_KEY_ENV],
                package: '@opencode/ai/providers/openai-compatible',
                settings: { baseURL: ctx.openai },
                models
              }
            }
          })
        },
        {
          title: 'OpenCode 1: add the gateway as a provider',
          where,
          text: 'Create the file if it does not exist. If it already has a "provider" section, add the "phlox-gw" entry to it.',
          code: connectJSON({
            $schema: 'https://opencode.ai/config.json',
            model: `phlox-gw/${ctx.model}`,
            provider: {
              'phlox-gw': {
                npm: '@ai-sdk/openai-compatible',
                name: 'Phlox-GW',
                options: { baseURL: ctx.openai, apiKey: `{env:${CONNECT_KEY_ENV}}` },
                models
              }
            }
          })
        },
        {
          title: 'Start OpenCode',
          code: 'opencode'
        }
      ],
      notes: ['Use /models inside OpenCode to switch between the listed routes.', 'OpenCode does not ask the gateway for its model list, so add new routes to the file when you want to use them.']
    };
  },

  aider: (ctx) => {
    const powershell = ctx.shell === 'powershell';
    const cont = powershell ? ' `' : ' \\';
    const keyRef = powershell ? `$env:${CONNECT_KEY_ENV}` : `"$${CONNECT_KEY_ENV}"`;
    const model = connectQuote(`openai/${ctx.model}`, ctx.shell);
    return {
      surface: 'Uses the OpenAI-compatible chat completions API',
      steps: [
        connectKeyStep(ctx),
        {
          title: 'Start Aider with the gateway as its endpoint',
          code: [
            `aider --openai-api-base ${connectQuote(ctx.openai, ctx.shell)}${cont}`,
            `  --openai-api-key ${keyRef}${cont}`,
            `  --model ${model}${cont}`,
            `  --weak-model ${model}`
          ].join('\n')
        }
      ],
      notes: [
        'The "openai/" in front of the model tells Aider to use its OpenAI-compatible client. It is not part of the route and is not sent to the gateway.',
        'Aider warns that it does not know the context window and cost of the model. That is expected for a route name it does not know; --no-show-model-warnings hides the warning.',
        'The weak model writes commit messages and summaries. Point --weak-model at a cheaper route if you have one.'
      ]
    };
  },

  cline: (ctx) => ({
    surface: 'Uses the OpenAI-compatible chat completions API',
    steps: [
      {
        title: 'Open Cline\'s settings and enter these values',
        text: 'Choose "OpenAI Compatible" as the API provider first; the other fields appear after that.',
        fields: [
          ['API Provider', 'OpenAI Compatible'],
          ['Base URL', ctx.openai],
          ['API Key', ctx.key],
          ['Model ID', ctx.model]
        ]
      }
    ],
    notes: [
      ctx.contextWindow
        ? `Cline does not ask the gateway about the model. Under Model Configuration, set the context window to ${ctx.contextWindow}, which is what this gateway has on record for the route.`
        : 'Cline does not ask the gateway about the model. Under Model Configuration, set the context window to match the model behind the route.'
    ]
  }),

  continue: (ctx) => ({
    surface: 'Uses the OpenAI-compatible chat completions API',
    steps: [
      {
        title: 'Add the gateway to your Continue configuration',
        where: connectHome('.continue/config.yaml', ctx.shell),
        text: 'If the file already has a "models" list, add only the entry that starts with "- name" to it.',
        code: [
          'name: Phlox-GW',
          'version: 0.0.1',
          'schema: v1',
          '',
          'models:',
          `  - name: ${JSON.stringify(`Phlox-GW ${ctx.model}`)}`,
          '    provider: openai',
          `    model: ${JSON.stringify(ctx.model)}`,
          `    apiBase: ${JSON.stringify(ctx.openai)}`,
          `    apiKey: ${JSON.stringify(ctx.key)}`,
          '    roles:',
          '      - chat',
          '      - edit',
          '      - apply',
          '    capabilities:',
          '      - tool_use'
        ].join('\n')
      }
    ],
    notes: [
      'The API key is stored in this file, so keep the file private.',
      'The tool_use capability lets Continue use the model in agent mode. Remove it if the model behind the route cannot call tools.'
    ]
  }),

  'openai-python': (ctx) => ({
    surface: 'Uses the OpenAI-compatible API',
    steps: [
      connectKeyStep(ctx),
      {
        title: 'Point the client at the gateway',
        code: [
          'import os',
          '',
          'from openai import OpenAI',
          '',
          'client = OpenAI(',
          `    base_url=${JSON.stringify(ctx.openai)},`,
          `    api_key=os.environ["${CONNECT_KEY_ENV}"],`,
          ')',
          '',
          'response = client.chat.completions.create(',
          `    model=${JSON.stringify(ctx.model)},`,
          '    messages=[{"role": "user", "content": "Say hello in one sentence."}],',
          ')',
          'print(response.choices[0].message.content)'
        ].join('\n')
      }
    ],
    notes: [
      'client.responses.create and client.embeddings.create work through the same client.',
      `The SDK also reads OPENAI_BASE_URL and OPENAI_API_KEY from the environment, if you would rather not change code.`
    ]
  }),

  'openai-node': (ctx) => ({
    surface: 'Uses the OpenAI-compatible API',
    steps: [
      connectKeyStep(ctx),
      {
        title: 'Point the client at the gateway',
        code: [
          'import OpenAI from "openai";',
          '',
          'const client = new OpenAI({',
          `  baseURL: ${JSON.stringify(ctx.openai)},`,
          `  apiKey: process.env.${CONNECT_KEY_ENV},`,
          '});',
          '',
          'const response = await client.chat.completions.create({',
          `  model: ${JSON.stringify(ctx.model)},`,
          '  messages: [{ role: "user", content: "Say hello in one sentence." }],',
          '});',
          'console.log(response.choices[0].message.content);'
        ].join('\n')
      }
    ],
    notes: [
      'client.responses.create and client.embeddings.create work through the same client.',
      'The SDK also reads OPENAI_BASE_URL and OPENAI_API_KEY from the environment, if you would rather not change code.'
    ]
  }),

  'anthropic-python': (ctx) => ({
    surface: 'Uses the Anthropic-compatible API',
    steps: [
      connectKeyStep(ctx),
      {
        title: 'Point the client at the gateway',
        code: [
          'import os',
          '',
          'from anthropic import Anthropic',
          '',
          'client = Anthropic(',
          `    base_url=${JSON.stringify(ctx.anthropic)},`,
          `    api_key=os.environ["${CONNECT_KEY_ENV}"],`,
          ')',
          '',
          'message = client.messages.create(',
          `    model=${JSON.stringify(ctx.model)},`,
          '    max_tokens=1024,',
          '    messages=[{"role": "user", "content": "Say hello in one sentence."}],',
          ')',
          'print(message.content[0].text)'
        ].join('\n')
      }
    ],
    notes: [
      'The base URL ends in /anthropic, without /v1. The SDK adds /v1/messages itself.',
      'The SDK also reads ANTHROPIC_BASE_URL and ANTHROPIC_API_KEY from the environment, if you would rather not change code.'
    ]
  }),

  'anthropic-node': (ctx) => ({
    surface: 'Uses the Anthropic-compatible API',
    steps: [
      connectKeyStep(ctx),
      {
        title: 'Point the client at the gateway',
        code: [
          'import Anthropic from "@anthropic-ai/sdk";',
          '',
          'const client = new Anthropic({',
          `  baseURL: ${JSON.stringify(ctx.anthropic)},`,
          `  apiKey: process.env.${CONNECT_KEY_ENV},`,
          '});',
          '',
          'const message = await client.messages.create({',
          `  model: ${JSON.stringify(ctx.model)},`,
          '  max_tokens: 1024,',
          '  messages: [{ role: "user", content: "Say hello in one sentence." }],',
          '});',
          'console.log(message.content[0].text);'
        ].join('\n')
      }
    ],
    notes: [
      'The base URL ends in /anthropic, without /v1. The SDK adds /v1/messages itself.',
      'The SDK also reads ANTHROPIC_BASE_URL and ANTHROPIC_API_KEY from the environment, if you would rather not change code.'
    ]
  }),

  curl: (ctx) => {
    const powershell = ctx.shell === 'powershell';
    // curl.exe is named explicitly because "curl" is an alias for a different
    // command in Windows PowerShell 5.
    const curl = powershell ? 'curl.exe' : 'curl';
    const cont = powershell ? ' `' : ' \\';
    const keyRef = powershell ? `$env:${CONNECT_KEY_ENV}` : `$${CONNECT_KEY_ENV}`;
    const body = (value) => {
      const json = JSON.stringify(value);
      // Windows PowerShell 5 drops double quotes when it passes an argument
      // to a native program unless they are escaped with a backslash.
      return powershell ? connectPowerShellQuote(json.replace(/"/g, '\\"')) : connectShellQuote(json);
    };
    const message = [{ role: 'user', content: 'Say hello in one sentence.' }];
    return {
      surface: 'Calls either API directly',
      steps: [
        connectKeyStep(ctx),
        {
          title: 'List the models your key can call',
          code: [`${curl} -sS ${connectQuote(`${ctx.openai}/models`, ctx.shell)}${cont}`, `  -H "Authorization: Bearer ${keyRef}"`].join('\n')
        },
        {
          title: 'Send an OpenAI-compatible chat request',
          code: [
            `${curl} -sS ${connectQuote(`${ctx.openai}/chat/completions`, ctx.shell)}${cont}`,
            `  -H "Authorization: Bearer ${keyRef}"${cont}`,
            `  -H "Content-Type: application/json"${cont}`,
            `  -d ${body({ model: ctx.model, messages: message })}`
          ].join('\n')
        },
        {
          title: 'Send an Anthropic-compatible message',
          code: [
            `${curl} -sS ${connectQuote(`${ctx.anthropic}/v1/messages`, ctx.shell)}${cont}`,
            `  -H "x-api-key: ${keyRef}"${cont}`,
            `  -H "anthropic-version: 2023-06-01"${cont}`,
            `  -H "Content-Type: application/json"${cont}`,
            `  -d ${body({ model: ctx.model, max_tokens: 1024, messages: message })}`
          ].join('\n')
        }
      ],
      notes: ['Any route can be called through either API. The gateway translates between them.']
    };
  },

  other: (ctx) => ({
    surface: 'Works with tools that accept a custom OpenAI or Anthropic endpoint',
    steps: [
      {
        title: 'For a tool with an "OpenAI-compatible" provider or a custom OpenAI base URL',
        fields: [
          ['Base URL', ctx.openai],
          ['API key', ctx.key],
          ['Model', ctx.model]
        ]
      },
      {
        title: 'For a tool with a custom Anthropic base URL',
        text: 'Most tools want this address without /v1 at the end.',
        fields: [
          ['Base URL', ctx.anthropic],
          ['API key', ctx.key],
          ['Model', ctx.model]
        ]
      }
    ],
    notes: [
      'Enter the model exactly as shown. It is a route name on this gateway, not a provider\'s model name.',
      'If a tool reports that the model was not found, check whether it adds a prefix of its own to the model name.'
    ]
  })
};
