// Package query provides a typed, shared cache and reactive queries for MyGo.
// Reuse a Client and definition pointers across windows. Cache operations are
// safe on workers. Fetch, Equal and Retry must be safe for concurrent use.
// Treat published values as immutable, including nested maps, slices and
// pointers. Copy mutable storage before publishing changes with SetData.
//
// Create subscriptions and mutations inside a UI Owner. Use their readers,
// Refetch, Mutate and Reset on the UI thread. Run blocking Ensure and
// MutateAsync on workers. Mutation hooks and optimistic rollbacks run on the
// UI thread. A page can share one WithActive handle across subscriptions.
//
// In App.Run, call AttachApp once and detach before Close. Tests can drive
// connectivity with SetOnline and SetMetered. Close cancels work and clears
// the cache. Subsequent writes are ignored, Ensure returns context.Canceled,
// and mounted results retain their last published snapshots.
package query
