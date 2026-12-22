# Setup and Changeover Timer

Times changeovers from the last good part of the old product to the first good part of the new one, step
by step, and compares them by product and crew. It follows the SMED method: it separates work that needs a
standing machine from work that does not, and shows how often that work is done too late.

**Status:** compiled with Go 1.27.5 and checked on Windows on 22 December 2026 by an automated run
through its pages, forms and API with test data. The calculations also have unit tests (`go test ./...`).
It has not been used in production, and no real machine control has been connected: try it with your own
data first.

## Features

- **Timer** with two buttons, "The machine stops now" and "First good part now". Every step has its own
  clock, steps can run side by side, and delays are timed with a reason.
- **Setup sheets** with a target time and internal and external steps. A sheet covers a product, a family
  or any product on each side; the closest one is used. Sheets can be printed and copied to another machine.
- **External work that came too late:** the part of external steps that was done while the machine stood.
- **Comparison by crew, new product, change, machine and family**, with median, best, worst, share on
  target and scrap. The like-for-like index takes out that crews get different changes.
- **New product by crew:** who is fastest at which product, to learn from that crew.
- **From-to matrix** of a machine with measured times, or targets where nothing has been measured.
- **Best order:** the order of up to 12 products with the least changeover time, compared with your plan.
- **Losses:** delays by reason with their share, time above target, and an optional cost.
- **Improvements** with owner and date, and the median before and after each one was finished.
- Past changeovers can be entered by hand or imported. A single odd one can be left out with a reason.
- CSV export of changeovers, comparisons, matrix and losses. Every correction is kept in the history.

<!-- included -->
## Included in the application

- Setup page that creates the first administrator with a one-time code from the console
- Users with four roles, password change and an administrator page to manage them
- API tokens with their own role, which can be revoked at any time
- Audit trail of changes, with who, when and what
- Download of a backup of all records from the browser
- Pages that adapt to phones, tablets and wide screens, and a print layout
- One program file with all pages inside: no database server, no Node.js, no Docker, no third-party packages
<!-- /included -->

## Run

Needs Go 1.24 or later. There are no other dependencies.

    go run .

Open http://127.0.0.1:8012. On the first start, the console prints a setup code for creating the
administrator.

| Variable | Default | Purpose |
| --- | --- | --- |
| `ADDR` | `127.0.0.1:8012` | Address to listen on. Use `0.0.0.0:8012` to reach it from other computers |
| `DATA_DIR` | `data` | Folder for the database. Back it up, or use "Download backup" |
| `TLS_CERT`, `TLS_KEY` | empty | Certificate files for HTTPS |
| `COOKIE_SECURE` | empty | Set to `true` behind an HTTPS proxy |

Use HTTPS when the application is reached over a network.

## Set up

1. Add machines, products with their family, crews and delay reasons.
2. Add setup sheets with a target and steps. Tick "External" for every step that does not need the
   machine to stand.
3. Plan a changeover. Start the external steps, press "The machine stops now" after the last good part and
   "First good part now" when the new product is right.

Past changeovers can be pasted from a spreadsheet, with eight columns separated by commas, semicolons or
tabs. If one line has an error, nothing is imported:

    machine,from,to,crew,last_good,first_good,scrap,note
    P1,A1,B1,Early,2026-05-31 14:05,2026-05-31 14:50,3,

## How the numbers are worked out

- Changeover time = first good part − last good part. Preparing and tidying up outside this time do not
  count.
- Median = middle value. It is used because a few very long changeovers would distort a mean.
- On target = changeovers within their target ÷ changeovers with a target × 100.
- Above target = sum of (time − target) over the changeovers that were slower.
- Like for like = total time of a group ÷ total of the medians of the same changes × 100. The same change
  means the same machine, old product and new product in the chosen period. Only changes that at least two
  crews have done count. 100 is as fast as all crews together, and less is faster.
- External work while standing = the part of an external step between the last and the first good part.
- Matrix and best order use the median of the last ten changeovers, then the target of the setup sheet. The
  best order uses the median of the machine for a change that is not known, and marks it "Assumed".
- The best order is exact: every order is tried by dynamic programming.
- Measured effect of an improvement = median of its setup sheet before it was closed − median after it.
- Cost = standstill in hours × the cost of an hour entered for the machine.

Two changeovers on one machine cannot overlap. The target and the steps are copied when a changeover is
planned, so later changes to a sheet do not change old records.

<!-- pages -->
## Pages

| Page | Address | Lowest role |
|---|---|---|
| Dashboard | `/dashboard` | Viewer |
| Changeovers | `/changeovers` | Viewer |
| Compare | `/reports/compare` | Viewer |
| From-to matrix | `/reports/matrix` | Viewer |
| Best order | `/reports/order` | Viewer |
| Losses | `/reports/losses` | Viewer |
| Setup sheets | `/sheets` | Viewer |
| Improvements | `/ideas` | Viewer |
| Machines | `/machines` | Viewer |
| Products | `/products` | Viewer |
| Crews | `/crews` | Viewer |
| Delay reasons | `/reasons` | Viewer |
| Users | `/admin/users` | Administrator |
| API tokens | `/admin/tokens` | Administrator |
| Audit trail | `/admin/audit` | Administrator |
| Download backup | `/admin/backup` | Administrator |
| Public start page | `/` | none |
| Health check | `/healthz` | none |
<!-- /pages -->

## Roles

| Role | Can do |
| --- | --- |
| Viewer | Read everything |
| Setter | Also plan, time, record and cancel changeovers, and manage improvements |
| Supervisor | Also manage machines, products, crews, reasons and setup sheets, correct and import changeovers, and leave them out of comparisons |
| Administrator | Also manage users, API tokens, the audit trail and backups |

## API

An administrator creates tokens under "API tokens". Reading needs a viewer token, sending a setter token.

    curl -X POST http://127.0.0.1:8012/api/v1/events -H "Authorization: Bearer TOKEN" \
      -d '{"machine":"P1","event":"last_good"}'

    curl -X POST http://127.0.0.1:8012/api/v1/events -H "Authorization: Bearer TOKEN" \
      -d '{"machine":"P1","event":"first_good","scrap":3}'

    curl -H "Authorization: Bearer TOKEN" http://127.0.0.1:8012/api/v1/machines
    curl -H "Authorization: Bearer TOKEN" "http://127.0.0.1:8012/api/v1/changeovers?status=done&since=2026-05-01"
    curl -H "Authorization: Bearer TOKEN" http://127.0.0.1:8012/api/v1/machines/1/matrix

`last_good` starts the earliest planned changeover of the machine. If nothing is planned, send the new
product as `to`, the `crew`, and `from` if the application does not know what is on the machine. The time
is the moment the message arrives. A repeated `last_good` changes nothing and answers 200 instead of 201.
A refused request answers 422 with an `error` text. The matrix gives a scheduling system the expected
minutes of every known change.

<!-- endpoints -->
### All API endpoints

| Method | Address | Lowest role |
|---|---|---|
| GET | `/api/v1/machines` | Viewer |
| GET | `/api/v1/changeovers` | Viewer |
| GET | `/api/v1/machines/{id}/matrix` | Viewer |
| POST | `/api/v1/events` | Setter |
<!-- /endpoints -->

## Limits

- Times are measured by people pressing buttons or by messages to the API. There is no driver for machine
  controls; the API was tested with a script, not with a machine.
- The application does not switch or lock a machine. It is not a safety function and does not replace
  lockout or the machine's instructions.
- The best order looks at changeover times only. Due dates, material and lot sizes are not considered.
- A difference between crews is a reason to ask, not a proof. With few changeovers it may be chance; no
  significance test is made. Check your local rules before you evaluate the work of people.
- Crews are compared, not single people. The application records which user pressed a button.
- The page refreshes steps every 5 seconds, so two devices can be up to 5 seconds apart.
- One server process per data folder. The database is held in memory, so it suits one plant rather
  than a whole group.

<!-- zenvosoft -->
## Data and security

- Data is stored in the data folder. Every change is written to disk before it is confirmed, and replayed after a crash.
- Passwords are stored as salted PBKDF2-SHA256 hashes with 600,000 rounds. API tokens are stored as hashes only.
- Sign-in is blocked for a few minutes after repeated wrong passwords, and sessions end after 12 hours.
- Forms are protected against cross-site requests, and pages are sent with a content security policy.
- The server listens on this computer only until you change `ADDR`. Turn on HTTPS before you use it over a network.
- To restore the records, save the backup as `snapshot.json` in an empty data folder and start the application. Files that the application keeps outside its records, where it has any, must be copied separately.

## Project layout

    main.go                 settings and start
    internal/domain/        records, business rules and calculations
    internal/handlers/      pages, forms, CSV exports and JSON API
    internal/platform/      storage, sign-in, audit trail and web server
    ui/templates/           HTML pages
    ui/static/              styles

Build one program file with `go build -trimpath -o bin/ .`

## About Zenvosoft

[Zenvosoft](https://www.zenvosoft.com) provides engineering and technology services for small and medium
businesses, with 20+ years of experience in software, automation and IT projects. We start with the work
your team does today, agree on a measurable result, and hand over code and documentation your team can maintain.

**What we do**

- [AI engineering](https://www.zenvosoft.com/services/ai-solutions)
- [Factory automation](https://www.zenvosoft.com/services/factory-automation)
- [Custom software](https://www.zenvosoft.com/services/custom-software-development)
- [Business automation](https://www.zenvosoft.com/services/business-process-automation)
- [Cloud and DevOps](https://www.zenvosoft.com/services/cloud-devops)
- [Data and analytics](https://www.zenvosoft.com/services/data-engineering-analytics)
- [Managed IT and security](https://www.zenvosoft.com/services/managed-it-cybersecurity)
- [Digital platforms](https://www.zenvosoft.com/services/commerce-digital-platforms)
- [SEO, technical SEO and AEO](https://www.zenvosoft.com/services/seo-technical-seo-aeo)

## Contact

Do you want this application adapted to your site, connected to your machines or ERP, or installed for you?

- Contact page: https://www.zenvosoft.com/contact
- Email: [hello@zenvosoft.com](mailto:hello@zenvosoft.com)
- Website: https://www.zenvosoft.com

## Contributors

Designed, written and maintained by **Zenvosoft**.

Copyright 2026 Zenvosoft.
<!-- /zenvosoft -->
