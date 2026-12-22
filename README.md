# Serial Number Genealogy Tracker

Links finished units to the components inside them. Scan parts and lots into a unit while it is built, then answer two questions quickly: what is inside this serial number, and which units did this lot reach?

**Status:** compiled with Go 1.27.5 and checked on Windows on 22 December 2026 by an automated run
through its pages, forms and API with test data. It has not been used in production: try it with your
own data and devices first.

## Features

- Parts tracked by serial number or by lot, each with a bill of material (BOM) and an optional serial number pattern.
- Each unit copies the BOM when it is registered, so later BOM changes do not rewrite older units.
- Build station: scan the unit, then scan its components. A component must be on the BOM, complete, not held, not expired and not fitted anywhere else.
- Remove and replace with reason and destination. Links are closed, never deleted.
- As-built structure (at first completion) and as-maintained structure (now), at every level.
- Where-used trace upwards, including places a component was removed from.
- Recall search by lot, supplier lot, serial number or supplier. It lists every affected outer unit, the path to the suspect item and the customer, with CSV export and one action to hold everything still in house.
- Hold, release, ship, return and scrap.
- Report of output, genealogy coverage and removed components.

## Rules

- A serial number is unique within its part. If two parts share a number, scan or type `PART|SERIAL`.
- A serial number can be fitted in one unit only. A unit or part can never contain itself, at any depth.
- A unit completes or ships only when every BOM line is fitted at all levels and nothing inside is on hold.
- After a unit is completed, held or shipped, only a quality lead can change its components. The change is recorded as service.
- Anyone who builds can place a hold. Only a quality lead can release one.
- A returned unit starts on hold. Good components can be salvaged from a scrapped unit.
- Lot quantity left = received − fitted now − scrapped after removal.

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

Needs Go 1.24 or later and nothing else.

    go run .

Open http://127.0.0.1:8007 and enter the setup code printed in the terminal.

| Variable | Default | Meaning |
|---|---|---|
| `ADDR` | `127.0.0.1:8007` | listen address |
| `DATA_DIR` | `data` | data folder; one running copy per folder |
| `TLS_CERT`, `TLS_KEY` | – | serve HTTPS |
| `COOKIE_SECURE` | – | set to `true` behind an HTTPS proxy |

## First steps

1. Add the parts, components first.
2. Open each assembly and add its BOM lines.
3. Receive lots, and register serial numbers of purchased components.
4. Register serial numbers of the assembly and open the build station.

<!-- pages -->
## Pages

| Page | Address | Lowest role |
|---|---|---|
| Dashboard | `/dashboard` | Viewer |
| Build station | `/station` | Assembler |
| Units | `/units` | Viewer |
| Lots | `/lots` | Viewer |
| Parts and BOMs | `/parts` | Viewer |
| Recall search | `/trace` | Viewer |
| Reports | `/reports` | Viewer |
| Users | `/admin/users` | Administrator |
| API tokens | `/admin/tokens` | Administrator |
| Audit trail | `/admin/audit` | Administrator |
| Download backup | `/admin/backup` | Administrator |
| Public start page | `/` | none |
| Health check | `/healthz` | none |
<!-- /pages -->

## Roles

| Role | Can do |
|---|---|
| Viewer | see everything, search, export |
| Assembler | register units, receive lots, fit and remove components in normal builds, complete, hold, ship |
| Quality lead | parts and BOMs, release, return, scrap, service changes, hold a whole recall |
| Administrator | also users, API tokens, audit trail, backup |

## API

Create a token under API tokens. Add `?part=NUMBER` when a serial number is used by more than one part.

    TOKEN=...
    BASE=http://127.0.0.1:8007/api/v1

    # register a serial number
    curl -X POST $BASE/units -H "Authorization: Bearer $TOKEN" \
      -d '{"part":"PUMP-10","serial":"P000123","work_order":"WO-88"}'

    # fit a component (qty is only for lots; leave it out to fit what is needed)
    curl -X POST $BASE/units/P000123/components -H "Authorization: Bearer $TOKEN" \
      -d '{"code":"LOT-551","qty":4,"station":"ST-3"}'

    # state, open lines, held material and structure
    curl $BASE/units/P000123 -H "Authorization: Bearer $TOKEN"

    curl -X POST $BASE/units/P000123/complete -H "Authorization: Bearer $TOKEN"
    curl -X POST $BASE/units/P000123/hold -H "Authorization: Bearer $TOKEN" -d '{"reason":"Leak test failed"}'

    # recall trace
    curl "$BASE/trace?code=LOT-551&history=true" -H "Authorization: Bearer $TOKEN"

Refused requests return 422 with `{"error":"..."}`.

<!-- endpoints -->
### All API endpoints

| Method | Address | Lowest role |
|---|---|---|
| POST | `/api/v1/units` | Assembler |
| GET | `/api/v1/units/{serial}` | Viewer |
| POST | `/api/v1/units/{serial}/components` | Assembler |
| POST | `/api/v1/units/{serial}/complete` | Assembler |
| POST | `/api/v1/units/{serial}/hold` | Assembler |
| GET | `/api/v1/trace` | Viewer |
<!-- /endpoints -->

## Limits

- No alternate or substitute parts on a BOM line, and no effectivity dates.
- The where-used and trace indexes are rebuilt in memory for each operation. This suits up to some hundreds of thousands of links; it is not a data warehouse.
- Lot numbers and supplier lots must be searched in full. Partial search is available on the lists.
- No label printing, ERP connection or email. Scanners must work as keyboards.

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
