// Package archcheck implements the repository guards that matter for structure:
// import layering and SDK isolation. File counts and line counts are deliberately
// not guarded -- size is not an architectural property, and a limit there only
// pushes code into arbitrary splits.
package archcheck