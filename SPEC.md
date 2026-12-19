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
| `fixtures/opensearch/<dataset>.json`, `.ndjson` | The same tables as OpenSearch indices, generated: the body that creates the index (settings and mappings), and a `_bulk` body with one document per row. |
| `schema/cases.schema.json` | A JSON Schema for the case files. |

All files are UTF-8. YAML files use YAML 1.2 features that every common parser supports: block and flow collections, plain, single-quoted and double-quoted scalars, and literal block scalars (`|-`).

## Dialects and engines

A **dialect** is a SQL target: `postgresql`, `mysql`, `sqlite`, `duckdb`, `bigquery`, `spark`, `opensearch`.

An **engine** is a dialect whose SQL the suite also executes: `postgresql`, `mysql`, `sqlite`, `duckdb`, `opensearch`. The first four are the ones every port can run in continuous integration; OpenSearch needs a running node, so a port runs it only if it can start one.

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
| `rows` | see below | The rows the generated SQL must select on a real engine. |
| `unexecuted` | see below | Why the case has no `rows`. |

A case has at least one of `sql`, `params` or `error`. A dialect appears in at most one of `sql`/`params.sql`, `error.dialects` and `unsupported`.

A case whose environment has a dataset, and which expects SQL on at least one engine, has either `rows` or `unexecuted`, never both. So every expectation that could be run is run, or says why not.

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

A case whose kind is `compile-error` always requires the `type-check` capability, because a port without a type checker has nothing that can reject the expression.

A runner that meets a kind it does not know treats it as "conversion must fail": a compile failure does not satisfy it.

### `unsupported`

The suite does not say what happens on these dialects. A runner must skip them and must not fail if the port happens to produce output.

### `rows`

`rows.dataset` names a table in `fixtures/datasets.yaml`, and `rows.ids` is the set of `id` values the condition must select.

The ids are what CEL gives for the expression on each row of the table. A row on which CEL evaluation would fail, such as `string_list[0]` on an empty list, is not selected.

A column that is NULL is CEL's `null`. CEL compares values of different types as unequal, so `adult != true` is true of a NULL `adult` and the row is selected, as it is by `adult IS NOT TRUE`. An operation that has no meaning for `null`, such as `!adult`, `string(adult)` or `int(adult)`, fails, and the row is not selected. SQL written for such an operation must therefore give NULL for NULL, never a value: `CASE WHEN adult THEN 'true' ELSE 'false' END` turns NULL into `'false'` and is wrong.

For each engine the port implements that is listed under `sql`, and not under `rows.except`, the runner must:

1. Load `fixtures/ddl/<engine>.sql`: execute each line in order, skipping blank lines and lines that begin with `--`. The file is UTF-8 and holds characters outside ASCII, so the connection must use UTF-8 (`utf8mb4` on MySQL).
2. Run `SELECT id FROM <dataset> WHERE <sql>`, where `<sql>` is the SQL **the port generated**, not the text in the suite.
3. Compare the returned ids with `rows.ids` as sets.

On OpenSearch there is no DDL. Instead, for each dataset, the runner deletes the index of that name if there is one, creates it with `PUT /<dataset>` and the body in `fixtures/opensearch/<dataset>.json`, and loads it with `POST /_bulk?refresh=true` and the body in `fixtures/opensearch/<dataset>.ndjson`. It runs `SELECT id FROM <dataset> AS <dataset> WHERE <sql>` through the SQL plugin (`POST /_plugins/_sql`), with the parameters of the parameterized SQL in the request's `parameters` array (`{"type": "string" | "long" | "double" | "boolean", "value": ...}`). The alias is needed: the plugin's current engine resolves a qualifier such as `product` in `product.price` only when it is an alias, and without one the query falls back to the plugin's legacy engine. See [Tested engines](#tested-engines) for what the mapping assumes.

The fixture SQL drops and recreates each table it defines and touches nothing else. So a runner may load it into a database that holds other tables, and may load it more than once.

`rows.except` lists engines on which the result is not asserted, each with the reason. It records a known difference between the expected text and CEL on that engine; the text is still checked there.

If the case also has `params`, the runner should do the same with the parameterized SQL and its bound values, on each engine listed under both `sql` and `params.sql`. A case with `rows` always has `sql`.

The session time zone must be UTC. The fixture SQL sets it, so the queries must run in the same session that loaded the fixtures.

A runner uses the SQL the port generated so that a port whose text differs from the suite still shows whether its SQL is correct.

### `unexecuted`

The reason a case has no `rows` although its environment has a dataset. Most often the expression is not a condition: `size(string_list)` is an int and cannot be a `WHERE` clause. Such a case names a second case that runs the same SQL inside a comparison.

A runner does nothing with `unexecuted`. The text checks of the case apply as usual.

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
- A port **without** a type checker cannot use `variables` directly. It must pass a schema built from the environment's dataset columns, or from `variables` when the environment has no dataset: a `list<T>` entry is a repeated field, and a `map<K,V>` entry is a JSON field.

**Map variables are JSON columns.** A variable of type `map<K,V>` is stored as one JSON column, as the dataset shows. The type alone does not tell a port that, so the runner must: it names every `map<K,V>` variable of the environment to the port's JSON-variables option (`WithJSONVariables` in Go, `withJsonVariables` in Java, `JsonVariables` in .NET, `json_variables` in Python), or marks it as a JSON field in the schema where the port reads that. This is part of building the environment, not a departure from the port's default options. Without it `page.title` is emitted as a column of a table called `page`, which cannot run.

**The strings extension.** A port with a CEL environment enables the CEL strings extension for a case that requires `strings-ext` or `format`, and not otherwise. A port with no environment to build has nothing to enable, and the rule does not apply to it.

**`format()`.** A port whose CEL library has the strings extension but no `format()` in it declares the function itself, for the cases that require `format`: the member function `string.format(list<dyn>) -> string`.

**`functions`.** A port with a type checker declares each listed function as a global overload with that signature. cel2sql translates the call; the function needs no implementation.

**Row-typed variables.** `object<name>` is a variable whose fields are the columns of the table `name` under `schemas`. It needs the `object-types` capability. When the environment has a dataset, the dataset is that table, under the same name, so the generated SQL, which qualifies each column with `name.`, runs against it as it stands.

Each entry under `schemas` is one column. A port with a type checker gives the field this CEL type:

| `type` | CEL type |
|---|---|
| `text` | `string` |
| `double precision` | `double` |
| `json`, `jsonb` | `dyn` |

With `repeated: true` the field is `list<T>`, where `T` is the type of the row above. `json: true` says the column holds JSON, and `jsonb: true` that on PostgreSQL it is `jsonb` and not `json`; a port passes both to its schema option, because the SQL for a JSON column differs from the SQL for a plain one. `element_type` is the type of one element of a repeated column, in the same vocabulary as `type`: `text` for strings, `json` or `jsonb` for objects. It may be absent, and then the schema does not say; a port passes the field without one (`product.keywords`, `product.aliases`).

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
| `matches-function` | Compile the function form `matches(string, string)`. CEL defines it beside the member form `string.matches(string)`, but not every CEL library has it. |
| `format` | Translate `format()`. |
| `strings-ext` | Compile the CEL strings extension functions, such as `split`, `join` and `lowerAscii`. |
| `native-arrays` | Target a dialect's native array type. |
| `json` | Translate access into JSON columns. |
| `object-types` | Declare a variable typed as a row of a table. |
| `sql-date-types` | Build the `sql-datetime` environment. |
| `type-check` | Reject an ill-typed expression at compile time. |

Skipping for a missing capability is not a failure and is not a gap: it is reported as a skip, with the capability named.

## Timestamp accessors

The ten accessors of a CEL timestamp have these results, from the CEL language definition (cel-spec, `doc/langdef.md`). Where SQL counts differently the expected text adjusts, and the cases in `cases/timestamps.yaml` are chosen so that an unadjusted form selects different rows.

| Accessor | Result |
|---|---|
| `getFullYear` | the year |
| `getMonth` | 0 to 11, 0 for January |
| `getDate` | day of the month, 1 to 31 |
| `getDayOfMonth` | day of the month, 0 to 30 |
| `getDayOfWeek` | 0 to 6, 0 for Sunday |
| `getDayOfYear` | 0 to 365 |
| `getHours`, `getMinutes`, `getSeconds` | whole numbers; a fraction of a second is dropped |
| `getMilliseconds` | the milliseconds within the second, 0 to 999 |

Where the SQL of an accessor is more than one term, such as `EXTRACT(MONTH FROM x) - 1` or `EXTRACT(MICROSECOND FROM x) DIV 1000`, it is written in parentheses when it is an operand of `+`, `-`, `*`, `/`, `%` or unary minus: `created_at.getMonth() * 2` is `(EXTRACT(MONTH FROM created_at) - 1) * 2`. Beside a comparison it needs none, and the comparison cases have none. An accessor of one term gets no parentheses, and one whose SQL is already in parentheses, such as BigQuery's `(EXTRACT(DAYOFWEEK FROM x) - 1)`, gets no second pair. The cases ending in `_in_arithmetic` and `_negated` check this.

On Spark, `getSeconds` is `second(x)`, not `EXTRACT(SECOND FROM x)`: Spark's documentation gives `EXTRACT(SECOND ...)` as "the seconds field, including fractional parts", a `DECIMAL(8, 6)`, while `second()` gives the whole second (Spark SQL built-in functions, datetime functions).

Without an argument the result is in UTC. With a zone name it is the local time in that zone. In the parameterized conversion the zone is a bound parameter and comes before the value it is compared with. SQLite has no time zone data, so an accessor with a zone must fail there with `unsupported-dialect-feature`.

## `indexOf` with an offset

`s.indexOf(sub, offset)` is the index of the first match of `sub` in `s` that starts at or after `offset`. A match that starts exactly at `offset` counts: `"Carol".indexOf("o", 3)` is 3. An offset at or beyond the end of the string gives -1, and a negative offset is an error (cel-go, `ext/README.md`, IndexOf: `'hello mellow'.indexOf('ello', 20)` is -1, `indexOf('ello', -1)` an error).

The SQL searches the suffix of `s` from the offset on, with the form used without an offset, and adds the offset back to the position found:

```sql
CASE WHEN POSITION(sub IN SUBSTRING(s, offset + 1)) > 0
  THEN POSITION(sub IN SUBSTRING(s, offset + 1)) + offset - 1
  ELSE -1 END
```

`POSITION` is each dialect's own form, as without an offset (`INSTR(haystack, needle)` on SQLite, `STRPOS(haystack, needle)` on BigQuery). A literal offset is folded into the position, `SUBSTRING(s, 4)` for 3, and written as it is in the sum, `+ 3 - 1`. An offset that is not a literal is a `SUBSTRING` position like any other, so on PostgreSQL it is `CAST(offset AS INTEGER) + 1` (see [`SUBSTRING` arguments](#substring-arguments)); in the sum it is written as it stands, without the cast and without parentheses, since it is added. An offset beyond the end needs no test: `SUBSTRING` from past the end is the empty string on every engine, in which nothing is found.

**A negative offset.** CEL rejects a negative offset to `indexOf` or `lastIndexOf` on every string, so a literal negative offset to either must fail conversion with `invalid-arguments`, on every dialect. Folded as usual it would give `SUBSTRING(s, 0)`, which runs and finds matches CEL never reports. An offset that is not a literal cannot be checked at conversion; a case with one keeps it from being negative on every row it selects (`strings/index_of_offset_expression`).

The cases are those beginning `strings/index_of_offset` and `strings/index_of_negative_offset`. They do not cover an empty `sub`, for which CEL gives the offset, clamped to the length of the string.

## `lastIndexOf` with an offset

`s.lastIndexOf(sub, offset)` is the index of the last match of `sub` in `s` that **starts** at or before `offset`. A match that starts exactly at `offset` counts, and may end after it: `"Carol".lastIndexOf("o", 3)` and `"Carol".lastIndexOf("ol", 3)` are both 3. An offset at or beyond the end of the string gives -1, even where the string holds a match, and a negative offset is an error (cel-go, `ext/README.md`, LastIndexOf: `'hello mellow'.lastIndexOf('ello', 20)` is -1, `lastIndexOf('ello', -1)` an error).

The SQL searches the prefix of `s` that ends where a match starting at `offset` would end, `SUBSTRING(s, 1, offset + LENGTH(sub))`, with the form used without an offset, and first tests that the offset is inside the string:

```sql
CASE WHEN LENGTH(s) > offset AND POSITION(REVERSE(sub) IN REVERSE(p)) > 0
  THEN LENGTH(p) - POSITION(REVERSE(sub) IN REVERSE(p)) - LENGTH(sub) + 1
  ELSE -1 END
```

where `p` is that prefix, written out each time. `LENGTH` and `POSITION` are each dialect's own forms, as without an offset (`CHAR_LENGTH` on MySQL, `STRPOS(haystack, needle)` on BigQuery). `SUBSTRING(s, 1, offset)` is wrong: it drops a match that starts at the offset. Ignoring the offset is wrong too: it finds a later match. A literal negative offset must fail with `invalid-arguments`. SQLite has no `REVERSE`, so `lastIndexOf` must fail there with `unsupported-dialect-feature`, with or without an offset; `strings/last_index_of_negative_offset` does not assert SQLite, where either failure may come first.

The cases are `strings/last_index_of` and those beginning `strings/last_index_of_offset`. They do not cover an empty `sub`, for which CEL gives the offset, clamped to the length of the string.

## `SUBSTRING` arguments

`s.substring(start, end)` is `SUBSTRING(s, start + 1, end - start)`. With both bounds literals the two numbers are folded, as in `strings/substring`. Otherwise:

- A literal start is folded into the position, and subtracted as a number in the length: `name.substring(1, size(name))` is `SUBSTRING(name, 2, LENGTH(name) - 1)`.
- A start that is not a literal is written in parentheses in the length, so that a start of more than one term is subtracted whole: `name.substring(size(name) - 2, size(name))` is `SUBSTRING(name, LENGTH(name) - 2 + 1, LENGTH(name) - (LENGTH(name) - 2))`. `LENGTH(name) - LENGTH(name) - 2` is -2.

PostgreSQL declares `SUBSTRING(text, integer [, integer])` only, and a CEL int is `bigint`, which does not convert to `integer` implicitly ("function substring(text, bigint, bigint) does not exist"). This is so for a `BIGINT` column such as `age`, and for any int bound as a parameter, which drivers send as `int8`. So on PostgreSQL each bound that is not an integer literal is written `CAST(x AS INTEGER)`, which also keeps it in one piece and needs no parentheses: `SUBSTRING(name, CAST(LENGTH(name) - 2 AS INTEGER) + 1, CAST(LENGTH(name) AS INTEGER) - CAST(LENGTH(name) - 2 AS INTEGER))`. The rule is the same for a bound whose SQL is already `integer`, such as `LENGTH(name)`, so that it does not depend on knowing the SQL type of each expression. A value beyond the range of `integer` fails on PostgreSQL. See `strings/substring_expression_start` and `strings/substring_expression_end`.

## JSON access on DuckDB

Before 2.0, DuckDB parses `->` and `->>` with lower precedence than whatever stands to their left in the same expression. Tested on 1.4.5 and 1.5.6:

- `age > 30 AND page->>'title' = 'test'` is read with `age > 30 AND page` as the left operand of `->>`, and fails ("Failed to cast value to numerical"). So does `x OR page->>'title' = 'test'`, and `NOT page->>'title' = 'test'`.
- `'test' = page->>'title'` is read as `('test' = page)->>'title'`, and fails ("Malformed JSON"). Parentheses around the whole comparison do not help.
- `page->>'title' = 'test'` on its own, or first inside a pair of parentheses, is read correctly.

2.0.0 reads all of these correctly. A form right on every tested version parenthesises the access, so on DuckDB a single-step JSON access is written in parentheses when it is an operand of a comparison, except in two places where nothing can precede it:

- the comparison is the whole condition and the access is its left operand: `page->>'title' = 'test'` (`basic/field_select`, `json/json_field_access`). The `WHERE` of a comprehension's subquery is a whole condition in this sense: `... AS _t(v) WHERE v->>'color' = 'red'` (`json/json_dyn_list_objects_exists`);
- the comparison is the whole of a parenthesised group, as the operand of `NOT` is: `NOT (page->>'title' = 'test')`.

Anywhere else it is parenthesised: `'test' = (page->>'title')`, `age > 30 AND (page->>'title') = 'test'`, and both sides of `(page->>'title') = 'test' OR (page->>'title') = 'about'`. An access that is a function argument begins its own expression and needs none: `json_each(doc->'labels')`. A chain of two or more steps is always parenthesised, because 2.0 misreads the chain itself (`json/json_nested_access`), and that includes a chain that is a function argument: `json_each((product.metadata->'specs'->'finishes'))` (`json/json_dyn_nested_list_membership`).

Parenthesising every access would also be correct. The rule keeps the bare form where the cases before v0.4.0 expect it, because that text is not wrong. PostgreSQL, MySQL and SQLite read all of these forms correctly, and need no parentheses.

A comprehension over a JSON array on DuckDB casts the array to `VARCHAR[]` and unnests it as a native list: `UNNEST(CAST(doc->'labels' AS VARCHAR[])) AS _t(l)`. The cast gives each element as text without its quotes, on every tested version. `json_each(x) AS l` names the row, a struct, so `l = 'x'` fails, and `UNNEST(doc->>'labels')` fails because `->>` gives text (`json/json_list_exists`, `json/json_array_exists`).

## Double literals

A CEL double literal is written in SQL from the shortest digits that read back as the same double, with a point or with an exponent depending on its magnitude:

1. **Digits.** Take the decimal with the fewest significant digits that reads back as the double, and of those the one closest to it. These are the digits of Go's `strconv.FormatFloat(x, 'e', -1, 64)`, .NET's `x.ToString("R", CultureInfo.InvariantCulture)` (.NET Core 3.0 and later) and Python's `repr(x)`. Java's `Double.toString` is not quite this: it never gives a single digit, and where the shortest is one digit it gives the closest two, which can differ (`Double.MIN_VALUE` is `4.9E-324`, where the rule gives `5e-324`).
2. **With a point** if the value is zero or its magnitude is at least 1e-4 and less than 1e15: the digits in positional notation, with a point and at least one digit after it. A whole number ends in `.0`.
3. **With an exponent** otherwise: d₁, then, if there is more than one digit, a point and the rest; then a lower-case `e`; then the exponent in decimal, with a minus sign if it is negative and no plus sign or leading zeros.
4. A negative value, `-0.0` included, begins with a minus sign.

| CEL | SQL |
|---|---|
| `2.0`, `-1.0`, `0.0`, `-0.0` | `2.0`, `-1.0`, `0.0`, `-0.0` |
| `1.5`, `14.5`, `50000.50` | `1.5`, `14.5`, `50000.5` |
| `100000.0`, `1e6`, `1.0e7` | `100000.0`, `1000000.0`, `10000000.0` |
| `123456789.5`, `999999999999999.0` | `123456789.5`, `999999999999999.0` |
| `0.0001` | `0.0001` |
| `1e15`, `10000000000000000.0`, `1E21`, `1e+22` | `1e15`, `1e16`, `1e21`, `1e22` |
| `-15000000000000000.0` | `-1.5e16` |
| `0.00001`, `0.00009999` | `1e-5`, `9.999e-5` |
| `1.7976931348623157e308`, `5e-324` | `1.7976931348623157e308`, `5e-324` |

The same text is written on every dialect, wherever the literal is, and however the CEL source spells the number. It is never a bare integer (`2`) and never a cast. A bound parameter carries its own type and is unaffected, provided the port binds a double as a floating-point value: a whole-number double bound as an integer divides as an integer on SQLite.

Written as an integer, the literal changes the result wherever the other operand is an integer in SQL:

- **Integer division.** On PostgreSQL and SQLite, `/` between two integers truncates toward zero: `7 / 4` is 1 and `-3 / 2` is -1, where `7.0 / 4.0` is 1.75 and `-3.0 / 2.0` is -1.5. On SQLite a JSON number that is a whole number is an integer, whatever its CEL type, so `((json_extract(x, '$.k')) + 0) / 2` truncates too. MySQL's `/` and DuckDB's `/` (1.4.5, 1.5.6 and 2.0.0) give a fraction for two integers, so on those two engines either text selects the same rows.
- **Overflow.** On PostgreSQL and DuckDB a literal such as `100000` is a 32-bit integer, and `100000 * 100000` fails ("integer out of range"; "Overflow in multiplication of INT32").

In CEL a double cannot be divided by or multiplied with an int, so `age / 2.0` fails to compile; the cases divide a double column, a JSON number, or another literal.

**A literal with a point is a decimal on some engines.** On MySQL (8.0, 8.4), DuckDB (1.4.5, 1.5.6, 2.0.0) and Spark (by its documentation) a number with a point and no exponent is an exact DECIMAL: `1.5` is `DECIMAL(2,1)`. With an exponent it is `DOUBLE`. PostgreSQL reads both forms as `numeric`, which holds every finite double; SQLite reads both as `REAL`, and BigQuery as `FLOAT64` (by its documentation). Against a double column, or a JSON number in the form of [JSON numbers](#json-numbers), which is a double on MySQL and DuckDB, a decimal becomes a double and the form makes no difference. Where two literals meet, the arithmetic is decimal and differs from CEL's:

- **Overflow on DuckDB.** A product of decimals whose widths fit in 64 bits is computed in 64 bits, and fails when the digits of the factors together do not fit: `123456789.5 * 123456789.5` and `100000.0 * 100000.0 * 100000.0` fail ("Overflow in multiplication of DECIMAL(18)"), and so does a product whose digits after the point exceed 38 ("Needed scale 40 ... Max scale is 38").
- **Lost digits on MySQL.** A product of decimals keeps at most 30 digits after the point.
- **Exact arithmetic.** `0.1 + 0.2 = 0.3` is true with decimals, and false with doubles, as in CEL. On PostgreSQL this holds in either form.

The suite accepts these to keep ordinary literals readable, and implementations write the form above anyway. `operators/double_literal_product_with_fraction` excepts DuckDB from its rows for this reason. The limit 1e15 keeps a literal with a point short: below it there are at most 15 digits before the point, so a literal of magnitude 1 or more is at most `DECIMAL(17,x)` on DuckDB and fits in 64 bits (`999999999999999.0` is `DECIMAL(16,1)`, and `999999999999999.0 * 10.0` succeeds). From 1e15 up, where `10000000000000000.0` would be `DECIMAL(18,1)` and its square fails on DuckDB, and below 1e-4, where products of a few small decimals run out of digits after the point, the exponent makes the literal a DOUBLE (`operators/double_literal_product_large`, `operators/double_literal_product_small`). No limit avoids the overflow entirely: two literals as ordinary as `123456789.5` overflow, because what overflows is the count of digits of all the factors together.

See the cases whose ids begin `operators/double_literal`, `json/json_number_divided_by_whole_double`, `json/json_array_objects_number_divided_by_whole_double` and `json/json_number_times_large_double`. Up to v0.9.0 the suite left open where an exponent began; no expectation of an earlier case changed when v0.10.0 fixed it.

## JSON numbers

A JSON value whose CEL type is a number, such as a value of a `map<string,int>` variable, is extracted as text and must be made a number before SQL uses it. It is written the same way wherever it appears, whether it is compared with a literal, compared with another expression, or an operand of arithmetic:

| Dialect | Form |
|---|---|
| postgresql | `(x->>'k')::numeric` |
| mysql | `(x->>'$.k') + 0` |
| sqlite | `(json_extract(x, '$.k')) + 0` |
| duckdb | `(x->>'k')::DOUBLE` |
| bigquery | `CAST(JSON_VALUE(x, '$.k') AS FLOAT64)` |
| spark | `(get_json_object(x, '$.k')) + 0` |
| opensearch | `(x.k)` |

Uncast, the text fails on PostgreSQL in arithmetic (`x->>'k' + 1` is `x->>('k' + 1)`) and against a column (`integer = text`), and on DuckDB and BigQuery in arithmetic. BigQuery has no `::` cast. See `json/json_int_comparison`, `json/json_int_arithmetic` and `json/json_int_compared_with_expression`.

As an operand of `*`, `/`, `%` or unary minus the form is written in parentheses, on every dialect: `((x->>'k')::numeric) * 1.5`, `((x->>'$.k') + 0) * 1.5`. Without them MySQL, SQLite and Spark read `(x->>'$.k') + 0 * 1.5` as the value plus 0.

The rule is the same for a JSON value whose CEL type is `dyn`, such as a field of a JSON column or of an element of a JSON list, when it is compared with a number or is an operand of arithmetic with one: the other operand says that it is a number. A field of the iteration variable of a comprehension over a list of objects (see [JSON lists](#json-lists)) is converted like any other, with the iteration variable in place of the column: `(i->>'qty')::numeric` over `jsonb_array_elements`, `(i.value->>'$.qty') + 0` over `JSON_TABLE`, `(json_extract(i.value, '$.qty')) + 0` over `json_each`, `(i->>'qty')::DOUBLE` over `UNNEST(CAST(... AS JSON[]))`, `CAST(JSON_VALUE(i, '$.qty') AS FLOAT64)`, `(get_json_object(i, '$.qty')) + 0`. Uncast, `i->>'qty' > 5` fails on PostgreSQL ("operator does not exist: text > integer") and DuckDB. See the cases whose ids contain `objects_number`.

In CEL a JSON number of type `dyn` is a `double`, as in CEL's conversion of JSON (`google.protobuf.Value`). CEL compares it with an int, so `i.qty > 5` holds for 10, but has no arithmetic between it and an int: `i.qty * 2` fails, and the cases write `i.qty * 1.5`.

## JSON lists

A list held in JSON is read the same way however its CEL type is known: as a `list<string>` value of a `map` variable (`doc.labels`), as a repeated JSON column (`product.tags`), or as a `dyn` value reached through a JSON column (`product.metadata.labels`, `product.metadata.specs.finishes`).

- **Every step of the path is read as JSON**, the last one too: `->` on PostgreSQL and DuckDB, `->` with one path on MySQL, `json_extract` on SQLite, `JSON_QUERY` on BigQuery, `get_json_object` on Spark. Text from `->>` is not a list, and `= ANY(...)` or `UNNEST(...)` of it fails.
- **Elements compared with a string are taken as text**, by membership (`json/json_list_membership`) and by a comprehension (`json/json_list_exists`), in the forms those cases give. That holds when the schema gives no element type (`json/json_array_untyped_membership`), because the value sought says what the elements are compared as. A JSON element taken as JSON and compared with a string fails on PostgreSQL and DuckDB, both of which read the string as JSON.
- **Elements that are objects are JSON values**, and a field of the iteration variable is read from them as from a column. `has()` on a path under it is written as `has()` on a column (`json/json_has_nested_field`), with the iteration variable in place of the column: `jsonb_extract_path(i, 'sku', 'code') IS NOT NULL` over `jsonb_array_elements` (`json/json_array_objects_has_nested`). On MySQL the `JSON_TABLE` column is `JSON`, since a `TEXT` column is NULL for an object; on DuckDB the array is cast to `JSON[]`. This holds however the list is reached: a `dyn` list under a JSON column, whose type says nothing of its elements, is read the same way as soon as a field of an element is read (`json/json_dyn_list_objects_exists`, `json/json_dyn_list_objects_has_nested`). The list itself is read as for elements taken as text: on MySQL `JSON_TABLE(x->>'$.k', ...)`, as in `json/json_dyn_list_exists`, which `JSON_TABLE` parses as JSON.

On PostgreSQL the functions follow the column, as `json/json_has_field_json_column` does: `json_array_elements_text` and `json_array_elements` for a `json` column, and the `jsonb_` functions for a `jsonb` one; a `jsonb_` function does not take `json` ("function jsonb_array_elements_text(json) does not exist"). On a `json` column `has()` on a path is a chain of `->`, `p->'sku'->'code' IS NOT NULL`, since `json` has no `jsonb_extract_path` and no `?`. The cases whose ids end in `_json_column` check this.

## Lists on SQLite

SQLite has no array type; a list is JSON text. It also has no function that joins two JSON arrays, and `||` joins their text: `json_array(1) || json_array(2, 3)` is `[1][2,3]`, which is not JSON. So on SQLite the concatenation of two lists, `a + b`, must fail with `unsupported-dialect-feature` (`operators/list_concat_in`, `operators/list_concat_literals_membership`, `operators/list_concat_columns_in`). Before v0.5.0 these cases did not assert SQLite.

## Limits

By default a port converts at most three comprehensions nested inside each other. Each level is a correlated subquery. With four or more, conversion must fail with `limit-exceeded` on every dialect (`comprehensions/nesting_at_limit`, `comprehensions/nesting_over_limit`). A port may let its caller change the limit; the cases use the default.

## Tested engines

The suite checks itself: continuous integration runs the SQL text of every case with `rows` on each engine below, and compares the result with the ids of the same case.

| Engine | Versions |
|---|---|
| PostgreSQL | 16, 17 |
| MySQL | 8.0, 8.4 |
| SQLite | the version on the CI image; 3.45 or later |
| DuckDB | 1.4.5, 1.5.6, 2.0.0 |
| OpenSearch | 3.5.0, single node, security plugin disabled |

An expectation must hold on every version listed. Some need a minimum version that the table implies but does not test:

- **PostgreSQL 14.** `getMilliseconds` is `FLOOR(EXTRACT(MILLISECONDS FROM x)) % 1000`. From 14 `EXTRACT` returns `numeric`, which has `%`; in 13 and earlier it returns `double precision`, and `%` on it is an error ("operator does not exist: double precision % integer").

DuckDB has no `LENGTH` for `BLOB` on any tested version; `size()` of bytes is `octet_length` there. DuckDB is listed three times because 2.0 changed the language: the `~` operator matches the whole string before 2.0 and any part of it from 2.0, and `UNNEST(list) AS x` names a struct before 2.0 and the element from 2.0, and `->`/`->>` bind more loosely than an operator to their left before 2.0. The suite expects the forms that mean the same on both sides, `regexp_matches(...)`, `UNNEST(list) AS _t(x)` and a parenthesised JSON access (see [JSON access on DuckDB](#json-access-on-duckdb)). The DuckDB drivers for Java, .NET and Python were still on 1.x when this was written.

What the fixtures assume, and a port's SQL may too:

- **Time zone.** The session is UTC, and a MySQL `DATETIME` or SQLite text timestamp holds UTC.
- **String comparison is exact.** CEL compares strings character by character. MySQL's default collation ignores case and accents, so the fixtures declare every MySQL string column `utf8mb4_0900_as_cs`. With the default collation `name = 'a'`, `LIKE` and `REGEXP` would also match `A`, and no SQL that cel2sql could reasonably emit prevents it. The converse holds too: a pattern with `(?i)` ignores case only if the SQL says so, so on MySQL it is `REGEXP_LIKE(x, pattern, 'i')` (`regex/case_insensitive_flag`).
- **MySQL collation of JSON_TABLE columns.** A column that `JSON_TABLE` returns has the connection's default collation, not the fixtures' `utf8mb4_0900_as_cs`. Comparing one with a string column of the fixtures fails on 8.0 and 8.4 ("Illegal mix of collations"). The cases where an element of a list meets a string column (`comprehensions/all_literal_list_string_column`, `comprehensions/exists_starts_with_element`) therefore except MySQL from their rows; with the default collation on both sides their expected text selects the right rows.
- **OpenSearch mappings.** Each dataset is an index of the same name with a strict mapping, generated by `conformance ddl`. A `string` is a `keyword`, so `=` and `LIKE` compare the whole value; an `int` is a `long`, a `double` a `double`, a `bool` a `boolean`, `bytes` are `binary`. A `timestamp` is a `date` in the default format; a `date`, `time` or `datetime` is a `date` whose only format is `strict_date`, `strict_hour_minute_second` or `strict_date_hour_minute_second`, which the SQL plugin reads as `DATE`, `TIME` and `TIMESTAMP`. A list of scalars is a multi-valued field of the element type. A map or JSON column is an `object` whose properties are the keys any row has, addressed by dot path (`page.title`, `product.metadata.specs.color`); a JSON array of objects anywhere in it is `nested`. A JSON number is a `double`, as in CEL, and a `map<string,int>` value a `long`. The runner raises `script.context.filter.max_compilations_rate`: the plugin runs each condition it cannot turn into a query as a new script, and the default limit, 75 every five minutes, is less than the cases need.
- **MySQL time zone conversion.** A timestamp accessor with a zone is written `CONVERT_TZ(x, '+00:00', zone)` on MySQL. That is right only because the column holds UTC, and it needs the time zone tables to resolve a zone name. The official container image loads them; a server without them returns NULL, so the condition selects nothing.

Known differences from CEL that the suite records and does not hide:

- **SQLite `LIKE`** ignores the case of ASCII letters, so `startsWith` and `endsWith` do too. `strings/starts_with` excepts SQLite from its rows for this reason.
- **Fractions of a second.** Two rows of the dataset have a fraction of a second, and the timestamp accessor cases use them: row 23 a whole number of milliseconds, row 26 not (250.4). No case yet runs `int(timestamp)` on them: CEL truncates, while the SQL expected on PostgreSQL and DuckDB rounds, and on MySQL keeps the fraction. See `casts/cast_int_epoch`.
- **`string(timestamp)`** gives a different string on every engine, none of them CEL's. See `casts/cast_string_from_timestamp`.
- **Zones written as an offset.** CEL also accepts a zone such as `+09:00`. No case uses one yet, because the SQL the implementations emit passes it through unchanged: PostgreSQL reads `AT TIME ZONE '+09:00'` with the sign reversed (10:00 UTC becomes hour 1, not 19), and DuckDB rejects it as an unknown zone. MySQL's `CONVERT_TZ` accepts it.
- **OpenSearch.** The SQL plugin differs from CEL in ways no SQL works around, and the cases that meet them except OpenSearch from their rows: `LIKE` ignores case (`strings/starts_with`); `LENGTH` counts UTF-8 bytes and there is no `CHAR_LENGTH` (`strings/size_string_comparison`, `strings/last_index_of`); `REGEXP` matches the whole string, where CEL's `matches()` matches any part of it (`regex/simple_match`, `regex/word_boundary`, `escaping/regex_backslash_quote`; a case whose pattern is anchored at both ends, starts and ends with `.*`, or happens to match whole values only selects the same rows either way); a JSON null is not indexed, so a key whose value is null cannot be told from a missing key (`json/json_has_field` and the other `has()` cases on a key that is null on some row); and `NOT x = v` matches a row where `x` is missing or NULL (`basic/not`, `json/json_access_negated`). Other cases except OpenSearch because the expected text does not run there; each says why in its `rows.except`, with the text that does select the right rows where one is known. The most common: `EXISTS (SELECT * FROM parent.field AS x WHERE ...)` runs only on the plugin's legacy engine, only over a top-level `nested` field, and not when the qualifier is the index name, so no case that uses it runs. `IS TRUE` and `IS NOT TRUE` also run on the legacy engine only, and select the right rows there.
- **Accessors on Spark.** The cases for `getMilliseconds` mark Spark `unsupported`: Spark's documentation lists no millisecond field for `EXTRACT`, and nothing can be run there to settle the right form. `getSeconds` is `second()`, as above; before v0.3.0 two cases expected `EXTRACT(SECOND ...)` on Spark, which is wrong for any timestamp with a fraction.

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
