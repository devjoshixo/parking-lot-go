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

Observed results (`go test -race -v ./...` and `go test -v -run TestTrafficSimulation -bench=BenchmarkParkUnpark -benchmem`):

- **12/12 tests PASS** with `-race` (covering exact allocation, duplicate-plate rejection and re-entry, double-unpark guard, pricing slabs, concurrent `Park`/`Unpark` stress, rollback on full lot, and `count/3` overflow quota).
- **Rush-hour traffic simulation (`TestTrafficSimulation`, `1.05s`, 48 concurrent workers, 33 spots across 3 floors):** `780` vehicles parked and unparked (`266` bikes with `126` overflows / `838` rejected; `360` cars with `56` overflows / `433` rejected; `154` trucks / `169` rejected), `₹16,150` revenue, `0` leaked spots.
- **Parallel benchmark (`BenchmarkParkUnpark-8`, 8 floors x 60 spots):** `599,787` ops at `2,035 ns/op`, `230 B/op`, `5 allocs/op`.
