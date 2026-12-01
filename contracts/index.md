# 契约

# 概念

* [事件目录](event-catalog.md) - 事件类型与信封契约
* [错误目录](error-catalog.md) - 错误码与 RFC 9457 映射
* [MCP 工具目录](mcp-tool-catalog.md) - MCP 工具、参数、scope 与风险等级
* [契约治理](README.md) - 契约目录的作用、工作方式与 CI 校验

# 资产

* [openapi.yaml](openapi.yaml) - OpenAPI 3.1 骨架：核心资源与机制端点
* [config-bundle.schema.json](config-bundle.schema.json) - 配置文件 JSON Schema
* [mcp-servers.schema.json](mcp-servers.schema.json) - `mcpServers` 归一化信封
* [check_closure.py](check_closure.py) - 闭合性检查（跨文档引用/定义/需求双向闭合）
* [check_consistency.py](check_consistency.py) - 定点回归检查
