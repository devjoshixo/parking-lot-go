# Multi-Floor Parking Lot (Go)

Thread-safe in-memory multi-floor parking lot in Go with per-floor locking, plate reservation/rollback, tiered hourly pricing, and `1/3` quota-capped overflow.

## Design

- **Locking:** `Parking.mu` protects `activePlates`, `tickets`, and `nextTicketID`. Each `Floor` has its own `sync.Mutex` for spot scans and mutations. `Park` reserves the plate under `Parking.mu`, unlocks, scans floors one lock at a time, and rolls back `activePlates` if all floors are full.
- **Overflow (2:1 Reserved vs Overflow):** `Park` searches all floors for an exact `SpotType` match first. If full, `TwoWheeler` can overflow into `Car` spots and `Car` into `Truck` spots up to `count / 3` spots per floor (`Truck` never overflows). `Unpark` decrements the floor's `overflowUsed` counter when freeing an overflowed spot.
- **Pricing:** `calculatePrice` rounds up via `math.Ceil(duration.Hours())` using fixed slabs: `<=6h` ₹15, `<=12h` ₹25, `>12h..24h` ₹30 (`days * 30` + remainder slab).

## Files

- [parking.go](parking.go) — Core `Parking`, `Floor`, `Spot`, `Ticket`, `Receipt`, `NewParking`, `Park`, `Unpark`, `Availability`, and `calculatePrice`.
- [parking_test.go](parking_test.go) — Unit tests, `-race` concurrency/rollback/overflow stress tests, rush-hour traffic simulation, and parallel benchmark.

## Verification

Run all tests with the Go race detector:

```bash
go test -race -v ./...
```

Observed results (`go test -race -timeout 10s -v ./...` and `go test -bench=BenchmarkParkUnpark -benchmem`):

- **12/12 tests PASS** with `-race` (`2.099s`): exact allocation, duplicate-plate rejection and re-entry, double-unpark guard, pricing slabs, concurrent `Park`/`Unpark` stress, rollback on full lot, `count/3` overflow quota, and rush-hour simulation.
- **Parallel benchmark (`BenchmarkParkUnpark-8`, 8 floors x 60 spots):** `599,787` ops | `2,035 ns/op` | `230 B/op` | `5 allocs/op`.

### Rush-Hour Traffic Simulation (`TestTrafficSimulation`)

48 concurrent workers, `1.05s`, 33 spots across 3 floors (`2` TwoWheeler, `6` Car, `3` Truck per floor), `-race`:

| Time | Bikes (Overflow / Rejected) | Cars (Overflow / Rejected) | Trucks (Rejected) | Revenue |
| --- | --- | --- | --- | --- |
| `250ms` | `77` (`34` / `230`) | `104` (`16` / `101`) | `42` (`39`) | `₹3,580` |
| `500ms` | `131` (`53` / `425`) | `201` (`29` / `217`) | `78` (`79`) | `₹7,725` |
| `750ms` | `195` (`81` / `639`) | `293` (`46` / `307`) | `113` (`132`) | `₹11,770` |
| `1000ms` | `265` (`114` / `844`) | `383` (`57` / `413`) | `155` (`178`) | `₹16,010` |
| `FINAL` | `265` (`114` / `844`) | `383` (`57` / `413`) | `155` (`178`) | `₹16,755` |

Totals: `803` vehicles parked and unparked, `0` leaked spots (`[CAR:6 TRUCK:3 TWO_WHEELER:2]` on all 3 floors).
