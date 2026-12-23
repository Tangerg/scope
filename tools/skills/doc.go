// Package skills provides tools with which a model lists the skills of a
// [Source] and reads their instructions and files. The tools never run a script
// of a skill.
//
// A result is one page of JSON. The model has to continue at next_cursor until
// a page has none before it can rely on the list or text. A cursor is valid
// only for the content that it was made for, so after a change the model has to
// start again.
package skills
