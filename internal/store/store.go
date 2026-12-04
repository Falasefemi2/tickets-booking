// Package store will hold SQL access for each aggregate.
//
// M2 only establishes the package and the schema-constraint tests. The first
// real queries arrive with the catalog read endpoints in M3, where this
// package will also define the Querier interface that lets a service compose
// several repository calls into one transaction.
package store
