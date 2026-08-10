; ── Functions ──────────────────────────────────────────────────────────
(function_item
  name: (identifier) @name
  parameters: (parameters) @params
  return_type: (_)? @return
  body: (block) @body) @function

; ── Struct methods (inside impl blocks) ───────────────────────────────
(impl_item
  type: (_) @receiver
  body: (declaration_list
    (function_item
      name: (identifier) @name
      parameters: (parameters) @params
      return_type: (_)? @return
      body: (block) @body) @method))

; ── Structs ───────────────────────────────────────────────────────────
(struct_item
  name: (type_identifier) @name
  body: (_)? @body) @struct

; ── Traits (Rust's interfaces) ────────────────────────────────────────
(trait_item
  name: (type_identifier) @name
  body: (declaration_list) @body) @interface

; ── Function calls ────────────────────────────────────────────────────
(call_expression
  function: (identifier) @callee) @call

(call_expression
  function: (field_expression
    field: (field_identifier) @method)) @method_call
