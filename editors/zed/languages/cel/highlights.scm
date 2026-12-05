; Syntax highlighting for CEL (Common Expression Language), adapted from the
; bufbuild/tree-sitter-cel grammar's own queries/highlights.scm. Node names
; follow that grammar; captures use Zed's standard highlight names.

; Operators
[
  "-"
  "!"
  "*"
  "/"
  "&&"
  "%"
  "+"
  "<"
  "<="
  "!="
  "=="
  ">"
  ">="
  "||"
] @operator

; Ternary operator
"?" @operator

(conditional_expression
  ":" @operator)

(map_entry
  ":" @punctuation.delimiter)

(field_initializer
  ":" @punctuation.delimiter)

; Punctuation
[
  "("
  ")"
  "["
  "]"
  "{"
  "}"
] @punctuation.bracket

"," @punctuation.delimiter

"." @punctuation.delimiter

; Keywords
"in" @keyword.operator

(reserved_keyword) @keyword

; Function calls
;
; Field names (function:, member:) are intentionally omitted: some runtime
; (e.g. Zed's WASM grammar host) does not resolve them, so these match the
; function/member by structure instead.
(call_expression
  (identifier) @function)

(absolute_expression
  (identifier) @function)

(member_call_expression
  (identifier) @function.method
  (arguments))

; Member access (message fields, enum values)
(select_expression
  "." [
    (identifier)
    (reserved_keyword)
  ] @variable.member)

; Literals
[
  (string_literal)
  (bytes_literal)
] @string

[
  (int_literal)
  (uint_literal)
] @number

(float_literal) @number.float

(true) @boolean
(false) @boolean
(null) @constant

(comment) @comment