# The conformance suite format

This document says what the data files mean and what a runner must do with them. A **port** is one implementation of cel2sql: the Go original, or the Java, .NET or Python library. A **runner** is the test code in a port that reads this suite and checks the port against it.

The words *must*, *must not* and *may* are used as requirements on a runner.

## Files

| Path | Contents |
|---|---|
| `cases/<group>.yaml` | Test cases. One file per group. |
| `environments.yaml` | The CEL variables each case can use. |
| `fixtures/datasets.yaml` | The tables that execution checks run against. |
| `fixtures/ddl/<engine>.sql` | The same tables as SQL, generated. One statement per line. |
| `schema/cases.schema.json` | A JSON Schema for the case files. |

All files are UTF-8. YAML files use YAML 1.2 features that every common parser supports: block and flow collections, plain, single-quoted and double-quoted scalars, and literal block scalars (`|-`).

## Dialects and engines

A **dialect** is a SQL target: `postgresql`, `mysql`, `sqlite`, `duckdb`, `bigquery`, `spark`, `opensearch`.

An **engine** is a dialect whose SQL the suite also executes: `postgresql`, `mysql`, `sqlite`, `duckdb`. These are the four every port can run in continuous integration.

A port need not implement every dialect. A runner skips the dialects its port does not have.

## A case

```yaml
- id: escaping/literal_backslash_quote
  note: A backslash before the closing quote must not let the value run on as SQL.
  cel: |-
    name == "x\\' OR 1=1 -- "
  env: default
  sql:
    postgresql: |-
      name = 'x\'' OR 1=1 -- '
    mysql: |-
      name = 'x\\'' OR 1=1 -- '
  params:
    sql:
      postgresql: name = $1
      mysql: name = ?
    values:
      - string: "x\\' OR 1=1 -- "
  rows:
    dataset: people
    ids: [4]
```

| Field | Required | Meaning |
|---|---|---|
| `id` | yes | `<group>/<name>`, where `<group>` is the file name without `.yaml`. Unique, and never reused for a different case. |
| `note` | no | Why the case exists. Not used by a runner. |
| `cel` | yes | The CEL expression. |
| `env` | yes | A name from `environments.yaml`. |
| `requires` | no | Capabilities the port needs. See [Capabilities](#capabilities). |
| `sql` | no | Expected output of the **inline** conversion, per dialect. |
| `params` | no | Expected output of the **parameterized** conversion. |
| `error` | no | Dialects on which conversion must fail. |
| `unsupported` | no | Dialects on which the case is not asserted, each with a reason. |
| `rows` | no | The rows the generated SQL must select on a real engine. |

A case has at least one of `sql`, `params` or `error`. A dialect appears in at most one of `sql`/`params.sql`, `error.dialects` and `unsupported`.

### Reading strings

A value written as a literal block scalar is exactly the characters on its line, with no escaping:

```yaml
    mysql: |-
      name = 'x\\'' OR 1=1 -- '
```

is the 25-character string `name = 'x\\'' OR 1=1 -- '`. The `-` after `|` means there is no trailing line break.

A value with white space at either end, or with a line break or tab in it, is double-quoted and uses YAML escapes: `"x\\' OR 1=1 -- "` is `x\' OR 1=1 -- `, ending in a space.

### `sql`

For each dialect listed that the port implements, the runner must:

1. Build the environment (see [Environments](#environments)) and compile `cel`.
2. Convert it with the port's inline conversion for that dialect, using the port's default options.
3. Compare the result with the listed text. They must be equal, character for character.

A dialect that is not listed under `sql`, `error` or `unsupported` is not asserted. That is a gap in the suite, not a statement that the dialect lacks the feature.

### `params`

`params.sql` is the expected SQL text of the parameterized conversion, per dialect, with placeholders in that dialect's default style. `params.values` is the expected parameter list, in order. It is the same for every dialect.

Each value is a one-entry map naming its type: `string`, `int`, `double`, `bool` or `bytes_hex`. The runner must compare both the type and the value, treating all of a language's integer types as `int` and all of its floating-point types as `double`.

A case can have both `sql` and `params`. They are checked independently.

### `error`

On each dialect in `error.dialects`, conversion must fail. If the case has both `sql` and `params` semantics in the port, both conversions must fail.

`error.kind`, when present, says what kind of failure:

| Kind | Meaning |
|---|---|
| `compile-error` | The expression is rejected by the CEL type checker, before conversion. |
| `unsupported-expression` | The expression is valid CEL that cel2sql does not translate. |
| `unsupported-dialect-feature` | cel2sql translates it, but not for this dialect. |
| `invalid-field-name` | An identifier is not a plain name, or is a reserved word. |
| `invalid-arguments` | A function was called with arguments cel2sql does not accept. |
| `invalid-regex` | A regular expression is malformed or refused as unsafe. |
| `invalid-duration` | A duration literal cannot be parsed or represented. |
| `limit-exceeded` | A nesting-depth or output-length limit was passed. |

A runner must check the kind when its port can tell kinds apart, and otherwise must check only that conversion failed. A runner must never count a failure to *compile* as satisfying any kind other than `compile-error`.

When `error.kind` is absent, the runner checks only that compilation or conversion failed.

A runner that meets a kind it does not know treats it as "conversion must fail": a compile failure does not satisfy it.

### `unsupported`

The suite does not say what happens on these dialects. A runner must skip them and must not fail if the port happens to produce output.

### `rows`

`rows.dataset` names a table in `fixtures/datasets.yaml`, and `rows.ids` is the set of `id` values the condition must select.

For each engine the port implements that is listed under `sql`, and not under `rows.except`, the runner must:

1. Load `fixtures/ddl/<engine>.sql` into an empty database: execute each line in order, skipping blank lines and lines that begin with `--`.
2. Run `SELECT id FROM <dataset> WHERE <sql>`, where `<sql>` is the SQL **the port generated**, not the text in the suite.
3. Compare the returned ids with `rows.ids` as sets.

If the case also has `params`, the runner should do the same with the parameterized SQL and its bound values, on each engine listed under both `sql` and `params.sql`. A case with `rows` always has `sql`.

The session time zone must be UTC. The fixture SQL sets it, so the queries must run in the same session that loaded the fixtures.

A runner uses the SQL the port generated so that a port whose text differs from the suite still shows whether its SQL is correct.

## Environments

Each entry in `environments.yaml` has:

| Field | Meaning |
|---|---|
| `variables` | Variable name to type. |
| `dataset` | The table whose columns back those variables, if the environment can be executed. |
| `requires` | Capabilities needed to build the environment. They apply to every case that uses it. |
| `functions` | Functions the environment declares beyond CEL's own, written as `name(argument types) -> result type`. |
| `schemas` | Table schemas to pass to the port's schema option, for environments that need one. |

Types are written as `string`, `int`, `double`, `bool`, `bytes`, `timestamp`, `duration`, `null`, `dyn`, `list<T>`, `map<K,V>` and `object<name>`. The `sql-datetime` environment also uses `sql.date`, `sql.time` and `sql.datetime`, described below.

- A port **with** a CEL type checker declares each variable with the corresponding CEL type. `null` is the CEL null type; a port that cannot declare a variable of null type declares it as `dyn`.
- A port **without** a type checker cannot use `variables` directly. It must pass a schema built from the environment's dataset columns: a `list<T>` column is a repeated field, and a `map<K,V>` column is a JSON field.

The CEL strings extension is enabled for a case that requires `strings-ext` or `format`, and not otherwise.

`object<name>` is a variable whose fields are the columns of the table `name` under `schemas`. It needs the `object-types` capability.

### The `sql-datetime` environment

This environment exists for SQL date and time values that CEL itself does not have. It needs the `sql-date-types` capability and declares, beyond its `variables`:

- Types `sql.date`, `sql.time`, `sql.datetime`, `sql.interval` and `sql.date_part`.
- Constants `YEAR`, `MONTH`, `DAY`, `HOUR`, `MINUTE`, `SECOND` of type `sql.date_part`.
- Functions `date(...)`, `time(...)`, `datetime(...)`, `timestamp(sql.datetime, string)`, `interval(int, sql.date_part)`, `current_date()` and `current_datetime(string)`.
- Operators `+` and `-` between each date or time type and `sql.interval`, and `>` between two `sql.date` values.
- Member functions `getFullYear`, `getMonth`, `getDayOfMonth` and `getMinutes` on the date and time types.

The reference declarations are in the Go library, `testutil/env.go`, function `NewTimestampEnv`.

## Capabilities

A capability is something a case needs that not every port has. A runner holds the list of capabilities its port has, and must skip a case that requires one it lacks.

| Capability | The port can |
|---|---|
| `regex` | Translate `matches()`. Individual dialects may still reject it. |
| `format` | Translate `format()`. |
| `strings-ext` | Compile the CEL strings extension functions, such as `split`, `join` and `lowerAscii`. |
| `native-arrays` | Target a dialect's native array type. |
| `json` | Translate access into JSON columns. |
| `object-types` | Declare a variable typed as a row of a table. |
| `sql-date-types` | Build the `sql-datetime` environment. |
| `type-check` | Reject an ill-typed expression at compile time. |

Skipping for a missing capability is not a failure and is not a gap: it is reported as a skip, with the capability named.

## Gaps

A port keeps a file, `conformance/gaps.yaml`, listing the cases it is known to fail:

```yaml
- id: durations/timestamp_minus_negative_duration
  dialects: [duckdb]
  reason: INTERVAL -30 MINUTE is a parser error on DuckDB.
  issue: https://github.com/SPANDigital/cel2sql/issues/000
```

`dialects` is optional; without it the gap covers every dialect.

A runner must:

- **Fail** when a case fails and is not listed.
- **Fail** when a case is listed and passes. A gap that has been closed is removed from the file in the same change that closes it.
- Report every listed case as an expected failure, not as a pass.

A gap is for a difference in behaviour. It is not for a missing capability, which `requires` already covers, and not for a dialect the port does not implement.

## Versions

The suite is released with tags `vMAJOR.MINOR.PATCH`.

- **Patch**: corrections to notes and documentation.
- **Minor**: new cases, new groups, new optional fields. A runner written for an earlier minor version keeps working, but may need new entries in `gaps.yaml`.
- **Major**: a change a runner must be updated for.

A port records what it has copied in `conformance/VERSION`: a release tag, or a full commit hash when it tracks an unreleased commit.

A runner ignores fields it does not know, so that a suite one minor version newer than the runner can still be read.

A case's expected output changes only when the old expectation was wrong. A change in what cel2sql should produce is a new case with a new id.
