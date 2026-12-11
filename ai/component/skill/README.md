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
   2. the `user_paths` configuration list, in decreasing priority;
   3. `~/.dubbo-admin/skills` (below the home directory reported by
      `os.UserHomeDir`).
4. **Built-in** — the skills embedded in the binary (`builtin`, on by default).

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
- the description, the body, or any `.md` / `.txt` file under the skill
  directory carries sensitive content: a credential assignment, a PEM private
  key, URL userinfo, or a private-range IPv4 address. The description and the
  reference contents are checked because they also enter the model context.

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

A built-in, enterprise or customer skill is curated knowledge shipped to every
deployment, so a broken or leaky asset fails `Init`. The user-level directory
is different: a user-level skill that fails validation is logged at ERROR with
the skill name and the reason, and is skipped, so a false positive in a
personal skill cannot keep the whole AI component from starting.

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
  builtin: true
  catalog_mode: auto
```

`allowed_private_cidrs` is optional and applies to every source. `catalog_mode`
is `auto` (inline while the catalog is under `inline_threshold` = 20,
search-only above it), `inline` or `search`. `search_top_k` defaults to 5.

## Scope

The first phase covers discovery, retrieval and loading only. Skills are
curated by the community (built-in) and by the deployment (enterprise,
customer and user directories); the deployment owns their content and the
startup validation above is the only gate.

There is no CLI for creating, validating or promoting skills, and no draft
store: the first phase does **not** include self-evolution (recording a
session's conclusion as a draft and promoting it after review). That flow is
deferred to a later phase.
