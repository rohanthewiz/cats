package orchestration

// Exports for the external test package (orchestration_test). It exists so a
// test can drive orchestration with packages that import orchestration, such
// as internal/inputenc (by way of browserproto), which an in-package test
// cannot import without a cycle.

// IsDroppable is isDroppable, the pane input queue's backpressure classifier.
var IsDroppable = isDroppable
