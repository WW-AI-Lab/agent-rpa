package skillpkg

import _ "embed"

// SchemaJSON 是嵌入的技能包 JSON Schema（draft 2020-12，规范源，设计 D1）。
//
//go:embed schema/skill-package.schema.json
var SchemaJSON []byte

// SchemaURL 是嵌入 schema 的 $id，供校验器编译引用。
const SchemaURL = "https://praxis.local/schemas/skill-package.schema.json"
