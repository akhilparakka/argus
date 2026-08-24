; ── Function declarations ─────────────────────────────────────────────
; Named function declarations.
(function_declaration
  name: (identifier) @name
  parameters: (formal_parameters) @params
  body: (statement_block) @body) @function

; ── Arrow functions assigned to const/let ────────────────────────────
(lexical_declaration
  (variable_declarator
    name: (identifier) @name
    value: (arrow_function
      parameters: (formal_parameters) @params
      body: (_) @body))) @function

; ── Arrow functions assigned to var ────────────────────────────────────
(variable_declaration
  (variable_declarator
    name: (identifier) @name
    value: (arrow_function
      parameters: (formal_parameters) @params
      body: (_) @body))) @function

; ── Constants (non-function values) ───────────────────────────────────
; const MAX_RETRIES = 3;
; Overlaps with the arrow-function patterns above are resolved in the
; extractor: the richer function capture wins, the constant is dropped.
(lexical_declaration
  "const"
  (variable_declarator
    name: (identifier) @name
    value: (_)? @value)) @constant

; ── Class declarations ─────────────────────────────────────────────────
; Named class declarations.
(class_declaration
  name: (identifier) @name
  body: (class_body) @body) @struct

; ── Class methods ───────────────────────────────────────────────────────
(class_declaration
  name: (identifier) @receiver
  body: (class_body
    (method_definition
      name: (property_identifier) @name
      parameters: (formal_parameters) @params
      body: (statement_block) @body) @method))

; ── Function calls ────────────────────────────────────────────────────
; Direct function call: foo()
(call_expression
  function: (identifier) @callee) @call

; ── Method calls ────────────────────────────────────────────────────────
; Member expression call: obj.method()
(call_expression
  function: (member_expression
    object: (_) @object
    property: (property_identifier) @method)) @method_call
