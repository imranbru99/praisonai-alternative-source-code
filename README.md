<p align="center"><img src="web/static/icon.svg" width="72" alt="Callsheet logo"></p>
<h1 align="center">Callsheet: PraisonAI alternative in Go</h1>
<p align="center">A team of agents in one readable YAML file: checked, compared, approved, tested and run.<br>Command line and server in one program. Full source code: public site, user panel, team roles, billing, support desk and admin.</p>

![A run next to its file: the lines of each task are marked, and every request, tool and check stands beside them](docs/screenshots/run.jpg)

## What it does

PraisonAI made it popular to describe a team of agents in a YAML file and start it from the command line. Callsheet takes that file seriously as a document. A person who does not write programs can read what the team may open, reach and spend, and nobody can widen that unnoticed.

- **A small, strict format**: agents with role, goal, tools and limits; tasks with order, parallel parts, conditions, repeats with a limit, and checks; typed inputs; tests. Names twice in a group, anchors, tabs, several documents and very deep files are refused. Every mistake has a line, a column and a proposal
- **One tidy form**: the formatter keeps comments, and a second time changes nothing. A JSON schema helps editors
- **A plan before a run**: the order, the texts that would be sent, and the most it can cost. Nothing is sent for it
- **What changes, in plain words**: “The agent reader gets the tool fetch.” “What stands in the paper delays.csv can now reach the host tides.example.org.” “One run may cost up to $0.90 instead of $0.40.”
- **Approval of rights**: a version that may do more waits for a manager or owner other than its author. One that may not do more counts at once. If a workspace has only one manager or owner, that person can approve their own
- **Runs beside the text**: every step knows its line. A run keeps the version and the papers it began with
- **Checks of results**: form, length, words, comparisons, and numbers that have to occur in the source, with up to three tries in all
- **Money that holds**: before each request the highest price is set aside for the run and for the month, also when many runs ask at the same moment. What could pass a limit is not sent
- **Go on without paying twice**: finished tasks and answered requests are kept. If a request was out when the server ended, the run waits for a person instead of asking again
- **Tests inside the file**: papers and answers are written down, also the bad ones. No model is needed
- **Narrow tools**: read a named text or table, filter, total, calculate with exact decimals, fetch a page from a named host. No tool runs commands or code
- **Four ways to begin**: by hand, on a schedule, by a signed webhook, or through a public form with limits for each day and visitor. There is an API as well
- **Taking over**: files with roles or agents and their tasks are read, and a list says line by line what was changed or left out

## Screenshots

| A version that waits for an approval | The editor with its checker |
| --- | --- |
| ![New rights in plain words beside the changed lines](docs/screenshots/version.jpg) | ![The text of a sheet with line numbers and the result of the check](docs/screenshots/edit.jpg) |

| A plan | A sheet and its rights |
| --- | --- |
| ![Tasks in their order and the highest cost](docs/screenshots/plan.jpg) | ![A sheet with the form to run it](docs/screenshots/sheet.jpg) |

| Schedule, webhook and form | What an old file becomes |
| --- | --- |
| ![Three ways to start a sheet](docs/screenshots/starts.jpg) | ![A new sheet and the list of what was changed](docs/screenshots/import.jpg) |

| Overview | Public site |
| --- | --- |
| ![Overview of a workspace](docs/screenshots/overview.jpg) | ![Home page](docs/screenshots/home.jpg) |

<p align="center"><img src="docs/screenshots/mobile.jpg" width="260" alt="A comparison of two versions on a phone"> <img src="docs/screenshots/form.jpg" width="260" alt="A public form on a phone"></p>

The harbour office and all other demo content are invented. Demo runs with agents are practice runs: their answers are written in the tests of the sheets, no model was asked, and the pages say so.

## A sheet

```yaml
sheet: Late ships
inputs:
  late_from: {type: number, ask: From how many minutes on?, default: 30}
limits:
  cost: 0.20
agents:
  writer:
    role: Writes for the crews at the berths
    goal: One page that a tired person understands in a minute
tasks:
  late:
    use: read_table
    with:
      paper: delays.csv
      where: minutes >= inputs.late_from
  digest:
    when: tasks.late.count > 0
    agent: writer
    do: |
      Write the digest for the crews.
      {{ tasks.late.result }}
    expect:
      max_words: 160
      numbers_from: [late]
    tries: 2
    save: digest.md
```

## The command line

These need no server and no model:

```bash
go build -o callsheet .
./callsheet check examples/harbour-digest.yaml
./callsheet plan examples/harbour-digest.yaml -input "week=week 20"
./callsheet test examples/harbour-digest.yaml
./callsheet run examples/overdue-invoices.yaml
```

`run` with agents asks the model at `LLM_BASE_URL` and needs its price in `LLM_PRICE_IN` and `LLM_PRICE_OUT`, in dollars for a million tokens. It opens only papers beside the sheet and writes files into `out`. Its journal in `.callsheet` holds inputs and answers, so keep that folder out of your repository. After a failure, `run -continue` goes on.

`diff -strict old.yaml new.yaml` ends with an error when the new file may do more. That makes it useful in a build server. `push` and `pull` connect a folder with a server through `CALLSHEET_URL` and `CALLSHEET_KEY`. A push never replaces a version you have not seen. `callsheet help` lists everything.

## API example

Create a key under **API keys**. In the demo, “Overdue invoices” is sheet 1:

```bash
curl -X POST "http://127.0.0.1:8080/api/v1/sheets/1/runs" \
  -H "Authorization: Bearer $API_KEY" \
  -H "Content-Type: application/json" \
  -d '{"id": "monday-1", "inputs": {"days": 7}}'
```

```bash
curl "http://127.0.0.1:8080/api/v1/takes/7" \
  -H "Authorization: Bearer $API_KEY"
```

The same `id` never starts a second run. A key can push versions but approves none, also when it belongs to a manager. Everything else is described under **Docs** in the running app.

## Business features in every workspace

| Area | What is included |
| --- | --- |
| Public site | Home, features, pricing, about, FAQ, blog, contact, status, API docs, terms, privacy, sitemap |
| Accounts | Sign-up, sign-in, password reset, device list, rate limits |
| Teams | Several workspaces per user, email invitations, seat limits |
| Billing | Plans with enforced limits, invoices, manual payment approval, Stripe Checkout with signed webhooks |
| Support | Ticket threads between customers and staff |
| API | REST API, scoped keys (read-only or read and write), 120 requests a minute per key |
| Data | Search, filters and CSV export in every module |
| Administration | Users, workspaces, invoices, support desk, messages, blog, email log, audit log, settings |
| Live updates | Notifications over server-sent events |

## Roles

| Role | Access |
| --- | --- |
| Owner | Everything in the workspace, including plan and payments |
| Manager | Approve versions of others, turn schedules, webhooks and forms on or off, model connections, ceiling, team, API keys, activity log |
| Editor | Write sheets and papers, start, stop and continue runs |
| Viewer | Read everything of the workspace, including inputs and answers of runs, and export |
| Support (platform) | Users and workspaces (read), tickets, contact messages |
| Administrator (platform) | The whole installation |

## Quick start

You need Go 1.27 or newer, or Docker.

```bash
git clone https://github.com/imranbru99/praisonai-alternative-source-code.git
cd praisonai-alternative-source-code
go run . -demo
```

Open http://127.0.0.1:8080 and sign in with `owner@demo.test` and `demo-pass-2026`. The same password works for `admin@`, `support@`, `manager@`, `editor@` and `viewer@demo.test`. The `-demo` flag is for local testing only.

### Production

```bash
cp .env.example .env
# set BASE_URL, ADMIN_EMAIL and ADMIN_PASSWORD in .env
docker compose up -d --build
```

Put a reverse proxy with HTTPS in front of port 8080 and set `TRUST_PROXY=true` in `.env`, so that limits count each visitor and not the proxy. The proxy has to add the visitor's address to `X-Forwarded-For`, and port 8080 should be reachable only through it. Back up the `data` volume: it holds the database and the encryption key.

## Connecting a language model

Callsheet works without one. Checking, formatting, planning, comparing, approving, testing, and sheets whose tasks use only tools and texts need no model.

With any OpenAI-compatible endpoint, agents can answer. Enter the price under **Costs** or in `LLM_PRICE_IN` and `LLM_PRICE_OUT`: without a price nothing is sent, because no limit could hold. More models can be added under **Models** and named in a sheet with `model:`.

- Inputs, papers, pages and answers are put in as marked material and are never read as part of the file. Braces in them stay braces. They cannot add a tool, open another paper or host, raise a limit or start another sheet
- A model can still be talked into a wrong answer by such a text. An agent that reads texts of strangers should have no tool it does not need, and results that matter need a check or a person
- A sheet has no place for a key, and texts that look like one are refused. Keys of connections are stored encrypted and sent only to their own address, and what a service says about an error is neither shown nor logged
- With `cache: true` the answer to exactly the same question is used again for up to 90 days. Without it, every run asks anew
- What a task contains is sent to the provider you connect, including the papers and inputs it uses
- Your provider's invoice is what counts. The amounts here are calculated from the tokens it reports and the price you entered

Set it for the whole server with `LLM_BASE_URL`, `LLM_API_KEY` and `LLM_MODEL`, or per workspace under **Settings**. Keys are stored encrypted with AES-GCM.

To let workspaces use a model on a private address, set `ALLOW_PRIVATE_NETWORK=true`. It is off by default so that users cannot reach your internal network.

## Technology

- Go with the standard library HTTP server, router and templates
- SQLite in WAL mode through a pure Go driver, so there is no CGO and no separate database
- Server-rendered pages with a small amount of plain JavaScript, no front-end build step
- One binary with every template and asset embedded
- PBKDF2 password hashing, cross-origin request protection, content security policy, private-address blocking for outgoing requests

```
main.go              start-up and shutdown
internal/platform    accounts, roles, billing, support, administration, module engine
internal/agent       model client and network safety
internal/yam         the strict reader and the formatter for YAML
internal/sheet       the format: names, checks, conditions, tables, comparison, schema, taking over
internal/crew        runs, tools, prices, plans and tests, without a database
internal/cli         the command line
internal/app         the server: versions, approvals, queue, starts, pages
examples             sheets and papers of the demo
web                  templates, styles, scripts
```

Run the checks with `go vet ./... && go test ./...`. They need no model and no network. One of them compares the YAML reader with PyYAML and is skipped where Python or PyYAML is missing.

## Known limits

- A sheet is approved for its rights, not for its wording. A version that may not do more counts at once, also when its text got worse. Tests are the tool for that.
- Editors can change papers without an approval. Sheets that open a paper read the new content in their next run. A manager who changes a model connection changes it for all approved sheets that use it.
- The highest cost rests on the prices you enter, one token for each byte sent, and a service that keeps to the longest answer. It was tested with a stand-in service, not with a paid one.
- The limit in minutes begins again when a run is continued.
- The page tool reads public HTTPS pages as text. It does not run their scripts, sign in, or fill forms. It was tested against local stand-ins and not on the open internet.
- The number check finds numbers that do not occur in the source. It does not notice a right number in a wrong sentence.
- Taking over a file was tested with files written for the tests in the common forms, not with a collection of real ones. Read the result before you store it.
- The tests ran on Linux with Chrome. Windows, macOS, other browsers and screen readers were not tried.
- One server process per database. SQLite suits small and medium teams, not multi-server clusters.
- Paid plans last one month and are renewed by a new payment. There is no automatic card renewal.
- The Docker files are provided as a starting point and were not run in the release checks.
- It was not run behind a real reverse proxy in the release checks. Check after the setup that limits count each visitor and not the proxy.
- Stripe and email need your own accounts and keys. Test them with your credentials before launch.
- The terms and privacy pages are templates and need legal review.

## License

[MIT](LICENSE)

Independent project. Not affiliated with, endorsed by or connected to PraisonAI or its authors. PraisonAI is mentioned only to describe the kind of software. No code, design or content of it is used.

## Contact

Built and maintained by **Imran Ahmed**. For custom development, installation, integrations or a tailored version of this project:

- Contact: https://imrandev.bd/contact
- Website: https://imrandev.bd
- GitHub: https://github.com/imranbru99
