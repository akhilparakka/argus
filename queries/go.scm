; ── Functions ──────────────────────────────────────────────────────────
(function_declaration
  name: (identifier) @name
  parameters: (parameter_list) @params
  result: (_)? @return
  body: (block) @body) @function

; ── Methods ────────────────────────────────────────────────────────────
(method_declaration
  receiver: (parameter_list) @receiver
  name: (field_identifier) @name
  parameters: (parameter_list) @params
  result: (_)? @return
  body: (block) @body) @method

; ── Structs ────────────────────────────────────────────────────────────
(type_declaration
  (type_spec
    name: (type_identifier) @name
    type: (struct_type) @body)) @struct

; ── Interfaces ─────────────────────────────────────────────────────────
(type_declaration
  (type_spec
    name: (type_identifier) @name
    type: (interface_type) @body)) @interface

; ── Function calls (for Pass 2 / indexer) ───────────────────────────────
(call_expression
  function: (identifier) @callee) @call

(call_expression
  function: (selector_expression
    operand: (_) @object
    field: (field_identifier) @method)) @method_call
