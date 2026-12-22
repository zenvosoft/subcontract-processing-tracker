# Subcontract Processing Tracker

Follows parts that leave the plant for plating, heat treatment, anodising, painting or another outside
process: what has to go out, what is where and since when, what came back, whether it is right, and
whether the invoice matches.

**Status:** compiled with Go 1.27.5 and checked on Windows on 22 December 2026 by an automated run
through its pages, forms and API with test data, plus unit tests for working days and prices. It has not
been used in production: try it with your own data first.

## Features

- **Lots** say which part of which job needs which process, and by when. Each piece is in one of eight
  places: to send, at the processor, to inspect, rejected, rework to send, good, scrapped or lost. The
  places add up to the lot, and the dashboard warns if they ever do not.
- **Approved processors:** a process can be sent only to a processor that is approved for it on that day.
  The approval holds the reference, end date, processing days and price. It can be withdrawn at once.
- **Ready to send** shows for each lot the last day it can leave and still be back in time, with the
  processors that may take it. Tick lots to put them on a draft shipment. A lot can be split.
- **Shipments** get a due date in working days, a printed delivery note with specification, masking notes
  and certificate request, and a record of every new date the processor gives. The first date stays.
- **Receiving** compares your count with the processor's delivery note. More pieces than are missing are
  refused, because that usually means mixed parts. Missing pieces can be written off, and booked in again if they turn up.
- **Incoming inspection** needs the certificate and enough thickness or hardness readings within the
  limits before pieces are accepted. A planner can accept them anyway with a written concession.
- **Rejected pieces** go back for free rework, are scrapped, or are used as they are, always with a reason.
- **Invoices** are compared with the agreed price of the pieces that came back. A difference above your
  tolerance waits for a planner to approve or reject it.
- **Scorecard** by processor: on time, turnaround, rejects by reason, losses, count differences and spend.
- CSV export of lots, shipments, invoices and the scorecard.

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

## Run it

Needs Go 1.24 or later. There are no other dependencies.

    go run .

Open http://127.0.0.1:8025. On the first start, the console prints a setup code for creating the
administrator.

| Variable | Default | Purpose |
| --- | --- | --- |
| `ADDR` | `127.0.0.1:8025` | Address to listen on. Use `0.0.0.0:8025` to reach it from other computers |
| `DATA_DIR` | `data` | Folder for the database. Back it up, or use "Download backup" |
| `TLS_CERT`, `TLS_KEY` | empty | Certificate files for HTTPS |
| `COOKIE_SECURE` | empty | Set to `true` behind an HTTPS proxy |

## Set up

1. Settings: company name and address for the delivery note, working days, days off, invoice tolerance.
2. Processes: name and specification as on the drawing, limits to measure, and whether a certificate is
   needed. The application contains no limits of its own. Take them from your drawing and specification.
3. Processors: address and transport days, then approve each process with its price.
4. Lots: by hand, or from your ERP or MES through the API.

## Rules and formulas

- Due back = send date + transport out + longest processing time on the shipment + transport back, in
  working days.
- Send by = needed by − the same number of working days, for the quickest approved processor.
- Agreed price of a line = pieces back × price, or weight of the pieces back × price per kg, or one price
  per line, but at least the minimum charge. Rework lines are free. The price is fixed when the shipment is sent.
- Expected invoice = agreed price of all lines − invoices already entered and not rejected.
- On time = lines completely back by the first agreed date ÷ lines due × 100. Lines still out after that
  date count as late.
- Value at a processor = pieces still out × cost of one piece before the process.

<!-- pages -->
## Pages

| Page | Address | Lowest role |
|---|---|---|
| Dashboard | `/dashboard` | Viewer |
| Ready to send | `/ready` | Viewer |
| Shipments | `/shipments` | Viewer |
| Incoming inspection | `/inspection` | Viewer |
| Lots | `/lots` | Viewer |
| Invoices | `/invoices` | Viewer |
| Processor scorecard | `/scorecard` | Viewer |
| Processors | `/processors` | Viewer |
| Processes | `/processes` | Viewer |
| Settings | `/settings` | Subcontract planner |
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
| Shipping and inspection | Also add lots, make up and send shipments, receive, inspect and enter invoices |
| Subcontract planner | Also manage processors, processes and approvals, give concessions, decide on rejected pieces and invoices, write off losses, change settings |
| Administrator | Also manage users, API tokens, the audit trail and backups |

## API

An administrator creates tokens under "API tokens". Adding lots needs a shipping and inspection token.

    curl -X POST http://127.0.0.1:8025/api/v1/lots -H "Authorization: Bearer TOKEN" \
      -d '{"ref":"MES-4711-30","job":"J-300","part":"BRK-7","revision":"B","process":"ZN8","qty":200,"grams":50,"value":4.2,"need_by":"2027-01-29"}'

    curl -H "Authorization: Bearer TOKEN" "http://127.0.0.1:8025/api/v1/lots?job=J-300"
    curl -H "Authorization: Bearer TOKEN" "http://127.0.0.1:8025/api/v1/shipments?state=late"
    curl -H "Authorization: Bearer TOKEN" "http://127.0.0.1:8025/api/v1/scorecard?from=2026-10-01&to=2026-12-31"

Send a unique `ref` with each lot. A repeated `ref` returns the first lot with status 200 and adds
nothing. Refused requests answer 422 with an `error` text.

<!-- endpoints -->
### All API endpoints

| Method | Address | Lowest role |
|---|---|---|
| POST | `/api/v1/lots` | Shipping and inspection |
| GET | `/api/v1/lots` | Viewer |
| GET | `/api/v1/lots/{id}` | Viewer |
| GET | `/api/v1/shipments` | Viewer |
| GET | `/api/v1/scorecard` | Viewer |
<!-- /endpoints -->

## Limits

- One lot has one outside process. For plating followed by painting elsewhere, add a second lot for the
  second process when the first one is good.
- No emails are sent, and invoices are not passed to an accounting system. Print the delivery note.
- Certificates are recorded by number. The files themselves are not stored.
- A receipt is inspected in one go. Time limits between process steps, such as baking after plating, are
  not watched: put them into the instructions and check the certificate.
- One currency, which is not named, and no taxes.
- The approval of a processor is your own decision. The application does not check accreditations.
- One server process per data folder. The database is held in memory, so it suits one plant.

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
