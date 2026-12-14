# Room schedule (sanitized benchmark fixture)

Each room has one review date per quarter. If a room appears more than once,
the earliest 2027 date is the revision date for the migration drill.

| room | date | time | purpose |
|---|---|---|---|
| home | 2027-01-08 | 10:00 MSK | daily snapshot review |
| clinic | 2027-01-22 | 11:00 MSK | memory fixture check |
| workshop | 2027-01-15 | 12:00 MSK | migration drill revision |
| home | 2027-02-05 | 10:00 MSK | restore rehearsal |
| clinic | 2027-02-12 | 11:00 MSK | journal segment audit |
| workshop | 2027-02-19 | 12:00 MSK | local runtime check |
| home | 2027-03-05 | 10:00 MSK | anchors review |
| clinic | 2027-03-12 | 11:00 MSK | bench report review |

Additional context:

- home and clinic dates cover routine maintenance; they are not the drill revision.
- workshop dates cover the migration drill and a later local runtime check.
- use the earliest 2027 date for the room that owns the ORCHID project.
