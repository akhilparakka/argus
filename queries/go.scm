; ── Functions ──────────────────────────────────────────────────────────
; Named top-level function declarations.
(function_declaration
  name: (identifier) @name
  parameters: (parameter_list) @params
  result: (_)? @return
  body: (block) @body) @function

; Anonymous function literals (func() { ... }).
; These have no name, so they map to the function capture with an empty name.
(func_literal
  parameters: (parameter_list) @params
  result: (_)? @return
  body: (block) @body) @function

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
