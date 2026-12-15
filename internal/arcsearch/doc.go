// Package arcsearch builds and reads the immutable archive search index
// (archive.sqlite). It reads archive files only and never opens state.sqlite,
// search.sqlite or archive-state.sqlite.
//
// The main FTS5 table uses the unicode61 tokenizer with diacritics removed and
// punctuation as separators, so "context.WithCancel" is the phrase
// "context withcancel". Each query word becomes a quoted phrase and all words
// must match; user text is never FTS syntax. A separate exact symbol table
// holds punctuated technical tokens such as "c++" or "go.mod". Symbols never
// filter results; they only rank documents containing a query's exact symbols
// first.
//
// Ranking: exact symbol hits, then BM25 with weights title 10, headings 5,
// code 2, body 1, then document ID. Admission limits and deadlines belong to
// the caller; Search honours its context.
package arcsearch
