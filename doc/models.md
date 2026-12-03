# Model access

## Per-project model access

`config.toml` says how each provider is reached (`[bedrock]`, `[vertex]`) and which one sandboxes
use by default (`model_access`). A flavor's `isolagent.toml` or a project's `.isolagent.toml` can
pick another one, for example Bedrock for one project and your Claude subscription for the rest:

```toml
# ~/.config/isolagent/config.toml
model_access = "subscription"
[bedrock]
region = "eu-north-1"
```

```toml
# <project>/.isolagent.toml
model_access = "bedrock"
```

- **The project's file wins over the flavor's,** which wins over `config.toml`. The start says which
  one chose: `model access: bedrock (from .isolagent.toml)`.
- **It's a choice only.** Regions, accounts, keys and the GCP project stay in `config.toml`, so a
  project can't send your credentials anywhere new. Naming a provider `config.toml` doesn't
  configure stops the start.
- **It's approved with the project file,** since it decides which of your accounts the agent uses:
  `vertex` gives the sandbox your gcloud token, `bedrock` uses your AWS account.
- **Without `model_access`,** a configured `[bedrock]` or `[vertex]` is everyone's default, as before.
- **Models can follow the project.** A flavor's or project's file can hold `[bedrock.models]` (the
  same keys as in `config.toml`). Each one set replaces `config.toml`'s, the project's over the
  flavor's; the rest stay. A `[bedrock]` key other than `models` is an error there.

## Amazon Bedrock

With `[bedrock]` in the config, the agent uses Claude on Amazon Bedrock instead of its own login.
isolagent sets the provider, region and models, and allows `bedrock.<region>.amazonaws.com` (the
inference profiles, listed at start) and `bedrock-runtime.<region>.amazonaws.com` (the models) for
that sandbox, logged as `POLICY … added by [bedrock]`. By default every sandbox uses it; to use it
for some projects only, see [Per-project model access](#per-project-model-access).

```toml
[bedrock]
region  = "eu-north-1"
# account = "prod"                          # role mode: an [aws] account; without it, an API key

[bedrock.models]
start  = "opus"                             # the slot (opus, sonnet, haiku) or id the agent starts on
opus   = "eu.anthropic.claude-opus-5-5"     # what each slot means on Bedrock: inference profile ids
sonnet = "eu.anthropic.claude-sonnet-4-6"
haiku  = "eu.anthropic.claude-haiku-5-5"    # Claude Code's background work (unset: sonnet), opencode's small model
# opencode = "us.openai.gpt-6.1-sol"        # opencode's main model when it differs (it runs any Bedrock model)
```

**Why slots.** Claude Code works with three models at once: the one you start on, and `haiku`
for background work such as summaries, whatever you start on. On Bedrock that needs `haiku` to have
an id: without one, Claude Code runs background work on `sonnet`, since Haiku may not be enabled
in every account or region. On Anthropic's API and Vertex its
defaults for the three always exist; on Bedrock they're inference profiles whose ids differ per
region and account, so each slot gets an explicit id here. opencode has one model and one small
model: `start` (or `opencode`) resolved through the slots, and `haiku`.

**Two ways to authenticate:**

| | API key (no `account`) | Role (`account = "<[aws] account>"`) |
|---|---|---|
| Needs | A Bedrock API key: `$AWS_BEARER_TOKEN_BEDROCK`, or the keychain item `bedrock-api-key` (`security add-generic-password -s bedrock-api-key -a "$USER" -w '<key>'` on macOS, `secret-tool store --label=isolagent-bedrock service bedrock-api-key` on Linux) | `[aws]` with that account, and a role you can assume that has the Bedrock permissions |
| In the VM | A placeholder. The gate adds the real key on the host, for the two Bedrock hosts only | Short-lived role credentials, through the `[aws]` profile (`AWS_PROFILE`). SigV4 signs with the secret, so it can't be added on the way |

**Model ids.** Newer Claude models on Bedrock can only be called through an inference profile, whose
id has a prefix: `eu.` for `eu-*` regions, `us.`, `apac.`, or `global.` for any region. A bare
`anthropic.claude-…` id fails. List what your account can use:

```sh
aws bedrock list-inference-profiles --region eu-north-1 --query "inferenceProfileSummaries[].inferenceProfileId"
```

`start` picks what the agent starts on; `opus`, `sonnet` and `haiku` say what the slots mean.
Without `start`, Claude Code starts on `opus`, which without an id is its own default Opus, billed
at the Opus rate. A model your account can't use fails with `AccessDeniedException`; enabling it
(model access, and the use-case form for the first Anthropic model) is done in the Bedrock console.

**Permissions.** From Claude Code's Bedrock docs: `bedrock:InvokeModel`,
`bedrock:InvokeModelWithResponseStream`, `bedrock:ListInferenceProfiles` and
`bedrock:GetInferenceProfile` on `inference-profile/*`, `application-inference-profile/*` and
`foundation-model/*`, plus `aws-marketplace:ViewSubscriptions` and `aws-marketplace:Subscribe` for
the first call to a model. For role mode with IAM Identity Center: a permission-set role
(`AWSReservedSSO_…`) can't be assumed, so create a role with just these permissions that your SSO
role may assume, and put its name in `[aws] role_name`.

**What isolagent sets.** Claude Code gets `CLAUDE_CODE_USE_BEDROCK=1`, `AWS_REGION`, `AWS_PROFILE`
(role mode), `ANTHROPIC_MODEL` and `ANTHROPIC_DEFAULT_{OPUS,SONNET,HAIKU}_MODEL`, and
`CLAUDE_CODE_DISABLE_NONESSENTIAL_TRAFFIC=1`: no update checks, telemetry or error reports, so a
Bedrock sandbox makes no connections to Anthropic or Datadog at all. There's no login prompt;
`/status` shows the provider and region. opencode gets `AWS_REGION`, `AWS_PROFILE` and
`OPENCODE_CONFIG_CONTENT`, which makes Bedrock its only provider, sets its model (`models.opencode`
when set, else `models.start`; a slot name becomes that slot's id; without one, `/models` picks)
and turns off its update check. `models.opencode` exists because opencode can run any Bedrock
model, an OpenAI one included, while Claude Code only runs Claude. opencode can't use an
application inference profile ARN as a pin.
