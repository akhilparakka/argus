; ── Functions ──────────────────────────────────────────────────────────
; Named top-level function declarations.
(function_declaration
  name: (identifier) @name
  parameters: (parameter_list) @params
  result: (_)? @return
  body: (block) @body) @function

; Anonymous function literals are deliberately NOT captured: they have no
; name to cite, and closures assigned to variables surface through the
; variable pattern below with a proper identity.

; ── Methods ────────────────────────────────────────────────────────────
; Method declarations with a receiver.
(method_declaration
  receiver: (parameter_list) @receiver
  name: (field_identifier) @name
  parameters: (parameter_list) @params
  result: (_)? @return
  body: (block) @body) @method

; ── Structs ────────────────────────────────────────────────────────────
; Named struct type declarations.
(type_declaration
  (type_spec
    name: (type_identifier) @name
    type: (struct_type) @body)) @struct

; ── Interfaces ─────────────────────────────────────────────────────────
; Named interface type declarations.
(type_declaration
  (type_spec
    name: (type_identifier) @name
    type: (interface_type) @body)) @interface

; ── Constants ──────────────────────────────────────────────────────────
; PACKAGE-LEVEL const declarations only (anchored to source_file) —
; function-local consts are runtime detail, not configuration surface.
; Each spec is captured individually so siblings get distinct ranges.
(source_file
  (const_declaration
    (const_spec
      name: (identifier) @name
      value: (_)? @value) @constant))

; ── Variables ──────────────────────────────────────────────────────────
; Package-level vars: config maps, sentinels, closure assignments.
; var PMPhaseToolMap = map[string][]string{"plan": {"view"}}
; var handler = func(w io.Writer) { ... }
(source_file
  (var_declaration
    (var_spec
      name: (identifier) @name
      value: (_)? @value) @variable))

; ── Function calls (bare) ──────────────────────────────────────────────
; Direct function call: foo()
(call_expression
  function: (identifier) @callee) @call

; Indirect call through a parenthesized expression: (fnVar)()
(call_expression
  function: (parenthesized_expression
    (identifier) @callee)) @call

; Call through a parenthesized selector: (s.Method)()
(call_expression
  function: (parenthesized_expression
    (selector_expression
      field: (field_identifier) @method))) @method_call

; ── Method calls ────────────────────────────────────────────────────────
; Selector expression call: s.Method()
(call_expression
  function: (selector_expression
    operand: (_) @object
    field: (field_identifier) @method)) @method_call
