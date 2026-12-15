// Package archive stores archived documents as plain files. The files are the
// source of truth; archive-state.sqlite holds only progress and may be lost
// and rebuilt with Reconcile. It never touches state.sqlite or search.sqlite.
package archive
