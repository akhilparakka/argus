; ── Function declarations ─────────────────────────────────────────────
(function_declaration
  name: (identifier) @name
  parameters: (formal_parameters) @params
  body: (statement_block) @body) @function

; ── Arrow functions assigned to const/let/var ─────────────────────────
(lexical_declaration
  (variable_declarator
    name: (identifier) @name
    value: (arrow_function
      parameters: (formal_parameters) @params
      body: (_) @body))) @function

; ── Class declarations ────────────────────────────────────────────────
(class_declaration
  name: (identifier) @name
  body: (class_body) @body) @struct

; ── Class methods ─────────────────────────────────────────────────────
(class_declaration
  name: (identifier) @receiver
  body: (class_body
    (method_definition
      name: (property_identifier) @name
      parameters: (formal_parameters) @params
      body: (statement_block) @body) @method))

; ── Function calls ────────────────────────────────────────────────────
(call_expression
  function: (identifier) @callee) @call

(call_expression
  function: (member_expression
    property: (property_identifier) @method)) @method_call
