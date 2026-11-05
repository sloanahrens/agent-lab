// Package hygiene holds repository hygiene checks. It has no runtime code:
// the test in this package scans the tree for the operator's name and fails
// on any occurrence that the allowlist does not excuse.
package hygiene
