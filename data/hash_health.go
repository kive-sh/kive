// This is free and unencumbered software released into the public domain.
// Anyone is free to copy, modify, publish, use, compile, sell, or distribute
// this software for any purpose. See the LICENSE file (The Unlicense).

package data

// HealthFailedAppliedHash is stored in applied_hash when a post-batch health
// gate fails or is cancelled after that allocation was promoted. Catalog shows
// rollout health_failed; the next deploy treats the allocation as needing restart.
const HealthFailedAppliedHash = "__kive_health_failed__"
