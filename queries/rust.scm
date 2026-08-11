; ── Functions ──────────────────────────────────────────────────────────
; Named top-level function items.
(function_item
  name: (identifier) @name
  parameters: (parameters) @params
  return_type: (_)? @return
  body: (block) @body) @function

; Closure expressions: |x| x + 1  or  |x| { x + 1 }
(closure_expression
  parameters: (closure_parameters) @params
  body: (_) @body) @function

; ── Struct methods (inside impl blocks) ───────────────────────────────
(impl_item
  type: (_) @receiver
  body: (declaration_list
    (function_item
      name: (identifier) @name
      parameters: (parameters) @params
      return_type: (_)? @return
      body: (block) @body) @method))

; ── Structs ───────────────────────────────────────────────────────────────
; Named struct items.
(struct_item
  name: (type_identifier) @name
  body: (_)? @body) @struct

; ── Traits (Rust's interfaces) ────────────────────────────────────────
; Named trait items.
(trait_item
  name: (type_identifier) @name
  body: (declaration_list) @body) @interface

; ── Function calls (bare) ─────────────────────────────────────────────
; Direct function call: foo()
(call_expression
  function: (identifier) @callee) @call

; Scoped path call: std::mem::drop()
(call_expression
  function: (scoped_identifier
    name: (identifier) @callee)) @call

; Generic bare call: foo::<T>()
(generic_function
  function: (identifier) @callee) @call

; Generic scoped call: std::mem::drop::<T>()
(generic_function
  function: (scoped_identifier
    name: (identifier) @callee)) @call

; ── Method calls ────────────────────────────────────────────────────────
; Field expression call: obj.method()
(call_expression
  function: (field_expression
    field: (field_identifier) @method)) @method_call

; Generic method call: obj.method::<T>()
(generic_function
  function: (field_expression
    field: (field_identifier) @method)) @method_call
