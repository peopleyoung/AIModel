"""Small, declarative subset accepted by the synthetic probe, never executable code."""
TEXT = {"type": "string", "minLength": 1, "maxLength": 2000}
NAME = {"type": "string", "minLength": 1, "maxLength": 100}
IDENTIFIER = {"type": "string", "pattern": "^[A-Za-z_][A-Za-z0-9_]{0,63}$"}


def record(properties, required=None):
    return {"type": "object", "properties": properties, "required": list(properties) if required is None else required,
            "additionalProperties": False}


def many(item):
    return {"type": "array", "items": item, "minItems": 1, "maxItems": 16}


def element(properties):
    return many(record({"name": NAME, "en_name": IDENTIFIER, **properties}))


ANSWER_SCHEMA = record({
    "objects": element({"category": {"const": "读写对象"}}),
    "attributes": element({"object": NAME, "type": {"enum": ["string", "integer", "number", "boolean"]}, "column": IDENTIFIER}),
    "behaviors": element({"object": NAME, "type": {"const": "命令"},
                          "params": many(record({"name": IDENTIFIER, "type": NAME, "required": {"type": "boolean"}})),
                          "returns": many(TEXT), "post": many(record({"field": NAME, "value": TEXT})),
                          "note": {**TEXT, "description": "Nuwa ledger semantics: 前置=<business precondition>；失败=<business failure effect>. These are declarations, never executable code."}}),
    "rules": element({"object": NAME, "attribution": {"const": "M3"}, "type": {"const": "校验"},
                      "expr": TEXT, "message": TEXT, "used_by": many(NAME)}),
    "events": element({"producer": NAME, "after": TEXT}),
    "scenes": element({"entry": NAME, "goal": TEXT,
                       "steps": many(record({"type": {"enum": ["action", "check", "fact"]}, "ref": NAME}))}),
    "flows": element({"flow_type": {"const": "协同流"}, "objects": many(NAME),
                      "activities": many(record({"name": NAME, "type": {"enum": ["开始", "场景调用", "结束"]},
                                                  "next": NAME, "use_case": NAME}, ["name", "type"]))}),
    "io": element({"cn_name": NAME, "kind": {"const": "table"}, "columns": many(record({"name": IDENTIFIER, "type": NAME}))}),
    "cases": element({"given": TEXT, "when": TEXT, "then": TEXT}),
})
