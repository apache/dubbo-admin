# Skill component

A skill is a directory holding a `SKILL.md` file with YAML frontmatter (`name`,
`description`) and a markdown body, plus optional reference files under
`references/`. A skill constrains how to investigate; it is never evidence
about the running system — facts are verified with the diagnostic tools.

## Sources and priority

The catalog is assembled from four sources in decreasing priority. A skill with
the same name in a higher-priority source overrides the lower-priority one.

1. **Enterprise** — `enterprise_paths`: the customer's architecture manual,
   produced offline and mounted into the deployment. Earlier paths win over
   later ones.
2. **Customer** — `customer_paths`: the skills the deployment itself
   accumulates. Earlier paths win over later ones.
3. **User** — the user-level skill directories, resolved in this order:
   1. the `DUBBO_ADMIN_SKILLS_DIRS` environment variable, holding paths
      separated by `os.PathListSeparator` (the same convention as `PATH`);
      blank entries are ignored;
   2. the `user_paths` configuration list, in decreasing priority;
   3. `~/.dubbo-admin/skills` (below the home directory reported by
      `os.UserHomeDir`).
4. **Built-in** — the skills embedded in the binary (`builtin`, on by default).

Every configured path in `enterprise_paths`, `customer_paths`, `user_paths` and
`DUBBO_ADMIN_SKILLS_DIRS` must be absolute. Configuration validation rejects a
relative path; when the bad path came from `DUBBO_ADMIN_SKILLS_DIRS` the error
names the variable. A relative directory is therefore never resolved against
the process working directory.

A directory that does not exist is an empty source, not an error: the same
configuration is expected to work across environments. The startup log prints
the effective sources, for example:

```
Skill component initialized skills=3 sources=enterprise=/opt/dubbo-admin/ai/enterprise-skills, customer=/etc/dubbo-admin/ai/skills, user=/home/ops/.dubbo-admin/skills, builtin catalog_mode=auto
```

## Startup validation

Every discovered skill is validated when the component initializes. The check
names the skill, the file and the problem when:

- `SKILL.md` cannot be read or parsed, or the frontmatter lacks `name` or
  `description`;
- the frontmatter name does not match the skill directory name;
- the body points at a reference file that does not exist, for example
  `` `references/network.md` ``;
- a reference path escapes the skill directory or is not a `.md` / `.txt` file
  (the same rule `read_skill_file` enforces);
- the name, description, `applies_to`/`origin` metadata, the body, or any
  `.md` / `.txt` file under the skill directory carries sensitive content: a
  credential assignment, a PEM private key, URL userinfo, or a private-range
  IPv4 address. All of these fields can enter the model context, so all of
  them are checked before a skill is exposed.

Reference files are read through `os.Root` rooted at the skill directory, so a
symbolic link that points outside the directory cannot be used to read another
file, and reads are capped at 256 KiB before the content is buffered.

The credential check is heuristic and must not turn ordinary documentation
into a startup failure. It ignores values that are visibly placeholders
(`<token>`, `${TOKEN}`, `xxx`, `***`, `REDACTED`, `changeme`, …) and non-ASCII
prose, so `password: <injected by the secret manager>` and a translated
explanation of where a secret comes from are accepted. A legitimate
private-network example, such as `kube-dns` at `10.96.0.10`, is accepted when
its range is listed in `allowed_private_cidrs`.

The failure policy depends on the source:

- a built-in, enterprise or customer skill that fails validation fails `Init`,
  because a half-loaded curated catalog is harder to diagnose than a failed
  startup;
- a user-level skill that fails validation is logged at ERROR with the skill
  name and the reason, and is skipped, so a false positive in a personal skill
  cannot keep the whole AI component from starting. Because the skipped skill
  never enters the catalog, a lower-priority source offering the same name —
  typically the built-in skill — remains active and takes over.

Curated prose can still trip a heuristic, for example a skill that documents
the shape of a `token: value` configuration line. `validation_allowlist` names
the skills whose sensitive-content findings the operator accepts: a named skill
is loaded and the findings are logged as warnings. The structural checks
(parsing, name/directory agreement, reference paths and the existence of every
reference file) are **not** relaxed, and the allowlist applies to every source.
The list matches by skill name, so if a higher-priority source shadows an
allowlisted name, the winning asset is the one covered. An allowlisted reference
file is also served at runtime even when a read-time re-check finds sensitive
content, with a warning; every other skill is re-checked on read.

Reference files are read live, after startup. Each read therefore re-applies
the sensitive-content detector to the bytes that are about to enter the model
context: a `.md` / `.txt` file added or changed after the scan that carries a
credential, private key, URL userinfo or non-allowlisted private address is
refused. Content that changed but stays clean is served normally, so the check
is a content gate, not a file-integrity check.

The inline act-prompt catalog is treated as untrusted data as well. Each skill
name and description is flattened to a single line, control characters and
whitespace runs are collapsed, and the description is capped, inside an explicit
`<skill-catalog>` data block. The act rules state that these entries have the
same trust level as tool output.

Adjacent braces in that metadata are separated by a space, so the rendered
catalog can never contain `{{` or `}}`. The legacy prompt builder (dotprompt)
and the compiled act policy (Go `text/template`) both parse their template
source; without neutralization a description such as `{{#if x}}` or `{{ foo }}`
could fail rendering or be interpreted as a template action. The escaping is
intentional and only affects how the inline catalog displays such text
(`{{ foo }}` appears as `{ { foo } }`): no template action is ever parsed or
executed from skill metadata, while the skill body returned by `load_skill` is
unchanged.

## Configuration

See `skill.yaml` for the full example. The relevant fields are:

```yaml
type: skill
spec:
  enterprise_paths:
    - /opt/dubbo-admin/ai/enterprise-skills
  customer_paths:
    - /etc/dubbo-admin/ai/skills
  user_paths:
    - /home/ops/.dubbo-admin/skills
  allowed_private_cidrs:
    - 10.96.0.0/12
  validation_allowlist:
    - legacy-architecture-manual
  builtin: true
  catalog_mode: auto
```

`allowed_private_cidrs` is optional and applies to every source.
`validation_allowlist` is optional: it lists skill names whose sensitive-content
findings are logged as warnings instead of failing validation, while structural
checks still apply. `catalog_mode` is `auto` (inline while the catalog is under
`inline_threshold` = 20, search-only above it), `inline` or `search`.
`search_top_k` defaults to 5.

The skill tools (`search_skills`, `load_skill`, `read_skill_file`) are internal
tools. They are only registered when the tools component has
`enable_internal_tools: true`. When the skill component is enabled without
them, the agent logs a warning at `Init` and omits the skill rules from the act
prompt, because those rules would name tools the model cannot call. In
`catalog_mode: inline`, the catalog listing is omitted together with the rules.

## Scope

The first phase covers discovery, retrieval and loading only. Skills are
curated by the community (built-in) and by the deployment (enterprise,
customer and user directories); the deployment owns their content and the
startup validation above is the only gate.

There is no CLI for creating, validating or promoting skills, and no draft
store: the first phase does **not** include self-evolution (recording a
session's conclusion as a draft and promoting it after review). That flow is
deferred to a later phase.
