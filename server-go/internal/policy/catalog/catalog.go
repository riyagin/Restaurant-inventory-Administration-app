// Package catalog holds the business policies, one file per policy. Each file
// declares the facts the policy judges, its parameters and its rules, and
// registers itself with policy.Register.
//
// Keep this package free of internal/service and internal/handler imports:
// services must be able to check a policy inside their own transactions, so
// the dependency runs service → catalog, never back. Compute what a rule
// needs (scores, counts) before calling Evaluate and pass it in the facts.
//
// No policy is registered at the moment: kasbon is agreed verbally between
// management and staff, so Kebijakan Kasbon (kasbon.request) was removed.
package catalog
