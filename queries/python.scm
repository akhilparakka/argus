; ── Functions ──────────────────────────────────────────────────────────
; Named top-level function definitions.
(function_definition
  name: (identifier) @name
  parameters: (parameters) @params
  return_type: (_)? @return
  body: (block) @body) @function

; ── Class methods ──────────────────────────────────────────────────────
(class_definition
  name: (identifier) @receiver
  body: (block
    (function_definition
      name: (identifier) @name
      parameters: (parameters) @params
      return_type: (_)? @return
      body: (block) @body) @method))

; ── Classes ────────────────────────────────────────────────────────────
(class_definition
  name: (identifier) @name
  body: (block) @body) @struct

; ── Module-level constants ─────────────────────────────────────────────
; UPPER_SNAKE assignments at module scope. The extractor drops non-UPPER
; names so runtime assignments don't pollute the constant kind.
(module
  (expression_statement
    (assignment
      left: (identifier) @name))) @constant

; ── Function calls ──────────────────────────────────────────────────────
; Direct function call: foo()
(call
  function: (identifier) @callee) @call

; ── Method calls ───────────────────────────────────────────────────────
; Attribute call: obj.method()
(call
  function: (attribute
    object: (_) @object
    attribute: (identifier) @method)) @method_call
