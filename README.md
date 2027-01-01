# cel2sql conformance suite

Test cases shared by every implementation of cel2sql, the library that turns a [CEL](https://cel.dev) expression into a SQL condition.

Browse the cases, the expected SQL for each dialect and what each implementation passes at **<https://spandigital.github.io/cel2sql-conformance/>**.

| Implementation | Language |
|---|---|
| [cel2sql](https://github.com/SPANDigital/cel2sql) | Go (the original) |
| [pycel2sql](https://github.com/SPANDigital/pycel2sql) | Python |
| [cel2sql4j](https://github.com/SPANDigital/cel2sql4j) | Java |
| [Cel2Sql.NET](https://github.com/SPANDigital/Cel2Sql.NET) | .NET |
| [cel2sql-rs](https://github.com/SPANDigital/cel2sql-rs) | Rust |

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
- `rows` is checked by running the generated SQL on PostgreSQL, MySQL, SQLite, DuckDB and OpenSearch.

Every case that can be run has `rows`. The few that cannot say why in `unexecuted`, and `conformance validate` refuses a case with neither.

A case names its environment in `env`: an entry of `environments.yaml` that declares the CEL variables and the table behind them.

```yaml
aliased:
  dataset: people
  variables:
    nick: string
    alt: string
    labels: dyn
  column_aliases:
    nick: name
    alt: name_1
```

- `variables` are declared to the CEL type checker. A runner also names each `map` and `dyn` variable to its port's JSON-variables option.
- `dataset` is the table in `fixtures/datasets.yaml` that the rows checks run against.
- `column_aliases`, optional, maps a variable to the SQL name of its column. A runner passes it to its port's column-aliases option: `WithColumnAliases` in Go and .NET, `withColumnAliases` in Java, `column_aliases` in Python, `column_alias` in Rust. Here `nick == "Alice"` is `name = 'Alice'`.

Text alone is not enough: the injection bug produced exactly the text its tests expected. Results alone are not enough either: they cannot cover BigQuery or Spark, and they let implementations drift apart in what they emit.

[SPEC.md](SPEC.md) defines every field and what a runner must do.

[PARITY.md](PARITY.md) shows what each implementation does with each case today. It is regenerated daily from the implementations' own gap lists.

## Layout

```
cases/                 the test cases, one file per group
environments.yaml      the CEL variables a case can use
fixtures/datasets.yaml the tables execution checks run against
fixtures/ddl/          the same tables as SQL, generated per engine
fixtures/opensearch/   the same tables as OpenSearch indices, generated
schema/                JSON Schema for the case files
ports.yaml             the implementations measured in PARITY.md
PARITY.md              generated: what each implementation passes
cmd/conformance/       the tool that validates, formats and generates
```

## Adopting the suite in an implementation

1. Copy `cases/`, `environments.yaml` and `fixtures/` into a `conformance/` directory, and record the tag in `conformance/VERSION`.
2. Write a runner that follows [SPEC.md](SPEC.md). A runner that starts its own engines takes the version of each from `CEL2SQL_CONFORMANCE_<ENGINE>_VERSION` when it is set, `CEL2SQL_CONFORMANCE_POSTGRESQL_VERSION=17` for example ([SPEC.md](SPEC.md#tested-engines)).
3. List the cases the implementation is known to fail in `conformance/gaps.yaml`, each with a reason.

The runner fails on any failure that is not listed, and on any listed case that passes. So a gap cannot appear unnoticed, and cannot linger after it is fixed.

## Adding or changing cases

```
go run ./cmd/conformance fmt        # rewrite case files in canonical style
go run ./cmd/conformance ddl        # regenerate fixtures/ddl/ and fixtures/opensearch/ after editing datasets.yaml
go run ./cmd/conformance validate   # what CI runs
go run ./cmd/conformance parity     # regenerate PARITY.md (reads GitHub)
```

- Take the expected SQL from an implementation whose output you have **run on a real database**, not from what looks right.
- Give a case `rows`: work out the ids from what CEL means, then run it. A case that only checks text can encode a bug. If the expression is not a condition, say so in `unexecuted` and add a second case that compares its value.
- If no row tells the right answer from a wrong one, add a row to `fixtures/datasets.yaml` rather than accept `ids: []`.
- A case's expected output changes only when the old expectation was wrong. New behaviour is a new case with a new id.
- Never reuse an id.

## The suite checks itself

For every case with `rows`, CI runs the SQL text the case expects on PostgreSQL 16 and 17, MySQL 8.0 and 8.4, SQLite, DuckDB 1.4, 1.5 and 2.0, and OpenSearch 3.5, and compares the result with the rows the same case expects:

```
go run ./cmd/conformance selfcheck mysql   # a SQL script to run after fixtures/ddl/mysql.sql
go run ./cmd/conformance expected mysql    # what that script must print
go run ./cmd/conformance opensearch http://localhost:9200   # load fixtures/opensearch, run, print the same lines
```

So an expectation cannot enter the suite unless it runs and returns the right rows. While the first cases were being written this found two defects in the Go library's own expected output:

- **MySQL list membership.** `name in ["a", "b"]` became `JSON_CONTAINS(JSON_ARRAY('a', 'b'), CAST(name AS JSON))`, which fails with "Invalid JSON text" for any value that is not itself JSON. The suite expects `JSON_OVERLAPS(JSON_ARRAY(name), JSON_ARRAY('a', 'b'))`.
- **DuckDB negative durations.** `INTERVAL -30 MINUTE` is a parser error on DuckDB. The suite expects `INTERVAL (-30) MINUTE`.

At first only 15 of 80 cases had `rows`. The rest had been exported from the Go library's test catalogue, which compares text. Running all of them found more: text that no engine accepts (`ARRAY[1, 2, 3][1]` and `CAST(TRUE AS BIGINT)` on PostgreSQL, `AT TIME ZONE` and a chained `->` on MySQL), text that runs and selects the wrong rows (`~` and `UNNEST(list) AS x` on DuckDB before 2.0, `CAST(TRUE AS CHAR)` on MySQL, which is `1`), and text that depends on the engine version. [SPEC.md](SPEC.md#tested-engines) lists the versions the suite runs on and what it assumes of them.

## Status

Five implementations use the suite: Go, Python, Java, .NET and Rust, each on all seven dialects. Each pins a release of the suite in its `conformance/VERSION` and lists the cases it fails in `conformance/gaps.yaml`. A new release comes first, with its cases and its SPEC text, and each implementation then adopts it in a change of its own, listing as gaps whatever it does not pass yet.

[PARITY.md](PARITY.md) and the [parity page](https://spandigital.github.io/cel2sql-conformance/parity.html) are regenerated daily from those files, and show the release each implementation pins and what it does with each case. v0.34.0 has 846 cases, 5673 units on seven dialects.

The suite is at version 0.x, so its format may still change.

## Licence

Apache License 2.0. See [LICENSE](LICENSE).
