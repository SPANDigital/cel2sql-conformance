# cel2sql conformance suite

Test cases shared by every implementation of cel2sql, the library that turns a [CEL](https://cel.dev) expression into a SQL condition.

| Implementation | Language |
|---|---|
| [cel2sql](https://github.com/SPANDigital/cel2sql) | Go (the original) |
| [cel2sql4j](https://github.com/SPANDigital/cel2sql4j) | Java |
| [Cel2Sql.NET](https://github.com/SPANDigital/Cel2Sql.NET) | .NET |
| [pycel2sql](https://github.com/SPANDigital/pycel2sql) | Python |

Each case is data: a CEL expression, the SQL it must become on each dialect, and the rows that SQL must select from a small table on a real database. Each implementation has a small runner that reads the cases and checks itself against them.

## Why

The four libraries were written one after another, each with tests copied by hand from the one before. They drifted. In December 2026 one SQL injection bug was found in all four, and had to be fixed and tested four times.

With one suite, a bug or a feature is written down once. Every implementation is measured against the same cases, and where one falls short it says so in a file, not by silently lacking a test.

## What a case looks like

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
  rows:
    dataset: people
    ids: [4]
```

- `sql` is checked as exact text, on all seven dialects.
- `rows` is checked by running the generated SQL on PostgreSQL, MySQL, SQLite and DuckDB.

Text alone is not enough: the injection bug produced exactly the text its tests expected. Results alone are not enough either: they cannot cover BigQuery, Spark or OpenSearch, and they let implementations drift apart in what they emit.

[SPEC.md](SPEC.md) defines every field and what a runner must do.

## Layout

```
cases/                 the test cases, one file per group
environments.yaml      the CEL variables a case can use
fixtures/datasets.yaml the tables execution checks run against
fixtures/ddl/          the same tables as SQL, generated per engine
schema/                JSON Schema for the case files
cmd/conformance/       the tool that validates, formats and generates
```

## Adopting the suite in an implementation

1. Copy `cases/`, `environments.yaml` and `fixtures/` into a `conformance/` directory, and record the tag in `conformance/VERSION`.
2. Write a runner that follows [SPEC.md](SPEC.md).
3. List the cases the implementation is known to fail in `conformance/gaps.yaml`, each with a reason.

The runner fails on any failure that is not listed, and on any listed case that passes. So a gap cannot appear unnoticed, and cannot linger after it is fixed.

## Adding or changing cases

```
go run ./cmd/conformance fmt        # rewrite case files in canonical style
go run ./cmd/conformance ddl        # regenerate fixtures/ddl/ after editing datasets.yaml
go run ./cmd/conformance validate   # what CI runs
```

- Take the expected SQL from an implementation whose output you have **run on a real database**, not from what looks right.
- Give a case `rows` whenever its environment has a dataset. A case that only checks text can encode a bug.
- A case's expected output changes only when the old expectation was wrong. New behaviour is a new case with a new id.
- Never reuse an id.

## The suite checks itself

For every case with `rows`, CI runs the SQL text the case expects on PostgreSQL, MySQL, SQLite and DuckDB, and compares the result with the rows the same case expects:

```
go run ./cmd/conformance selfcheck mysql   # a SQL script to run after fixtures/ddl/mysql.sql
go run ./cmd/conformance expected mysql    # what that script must print
```

So an expectation cannot enter the suite unless it runs and returns the right rows. While the first cases were being written this found two defects in the Go library's own expected output:

- **MySQL list membership.** `name in ["a", "b"]` became `JSON_CONTAINS(JSON_ARRAY('a', 'b'), CAST(name AS JSON))`, which fails with "Invalid JSON text" for any value that is not itself JSON. The suite expects `JSON_OVERLAPS(JSON_ARRAY(name), JSON_ARRAY('a', 'b'))`.
- **DuckDB negative durations.** `INTERVAL -30 MINUTE` is a parser error on DuckDB. The suite expects `INTERVAL (-30) MINUTE`.

## Status

Version 0.x: the format may still change while the four runners are written. The first cases come from the Go library's shared catalogue, plus the escaping and duration cases from the December 2026 fixes.

## Licence

Apache License 2.0. See [LICENSE](LICENSE).
