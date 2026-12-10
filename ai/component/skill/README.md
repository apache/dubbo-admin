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

Every discovered skill is validated when the component initializes. `Init`
fails and names the skill, the file and the problem when:

- `SKILL.md` cannot be read or parsed, or the frontmatter lacks `name` or
  `description`;
- the frontmatter name does not match the skill directory name;
- the body points at a reference file that does not exist, for example
  `` `references/network.md` ``;
- a reference path escapes the skill directory or is not a `.md` / `.txt` file
  (the same rule `read_skill_file` enforces);
- the body carries sensitive content: a credential assignment, a PEM private
  key, URL userinfo, or a private-range IPv4 address.

A skill is troubleshooting knowledge shipped to every deployment, so a broken
or leaky asset is a startup failure rather than a silently skipped entry.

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
  builtin: true
  catalog_mode: auto
```

`catalog_mode` is `auto` (inline while the catalog is under `inline_threshold`
= 20, search-only above it), `inline` or `search`. `search_top_k` defaults to
5.

## Scope

The first phase covers discovery, retrieval and loading only. Skills are
curated by the community (built-in) and by the deployment (enterprise,
customer and user directories); the deployment owns their content and the
startup validation above is the only gate.

There is no CLI for creating, validating or promoting skills, and no draft
store: the first phase does **not** include self-evolution (recording a
session's conclusion as a draft and promoting it after review). That flow is
deferred to a later phase.
