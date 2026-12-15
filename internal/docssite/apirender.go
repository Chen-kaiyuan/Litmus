package docssite

import (
	"bytes"
	"encoding/json"
	"fmt"
	"html"
	"sort"
	"strings"

	"gopkg.in/yaml.v3"
)

// OpenAPI 规范 → API 文档 HTML（左目录 + 端点双栏 + 嵌套字段卡片 + cURL 请求窗体）。
// 白底代码块）。服务端一次渲染（sync.Once 缓存），注入 /docs 页面，无需前端 JS 渲染。
type paramRow struct {
	Name     string
	Type     string
	Desc     string
	Required bool
	Example  string
}

type respDoc struct {
	Code        string
	Desc        string
	ExampleJSON string
}

type endpointDoc struct {
	OpID         string
	Method       string
	Path         string
	Summary      string
	Desc         string
	PathFields   []*fieldNode
	QueryFields  []*fieldNode
	HeaderFields []*fieldNode
	BodyFields   []*fieldNode // JSON body 字段树
	BodyRows     []paramRow   // multipart body 平面字段（-F 示例与表格用）
	BodyType     string
	BodyRequired bool
	BodySchema   map[string]interface{}
	Responses    []respDoc
}

type tagDoc struct {
	Name      string
	Desc      string
	Endpoints []endpointDoc
}

// fieldNode 字段卡片节点（嵌套对象以子卡片递归展示，不平铺）。
type fieldNode struct {
	Name     string
	Type     string
	Desc     string
	Example  string
	Required bool
	Children []*fieldNode
}

var methodOrder = map[string]int{"get": 0, "post": 1, "put": 2, "patch": 3, "delete": 4}

// renderDocsHTML 渲染整块 API 文档 HTML（含左侧目录 + 主内容）。
func renderDocsHTML(specRaw []byte) string {
	var spec map[string]interface{}
	if err := yaml.Unmarshal(specRaw, &spec); err != nil {
		return `<p style="color:#dc2626">OpenAPI 规范解析失败：` + html.EscapeString(err.Error()) + `</p>`
	}
	tags := buildDocModel(spec)
	var b strings.Builder
	b.WriteString(`<div class="api-wrap"><aside class="api-nav"><nav id="api-toc">`)
	for _, t := range tags {
		b.WriteString(`<div class="toc-group" data-gname="` + html.EscapeString(strings.ToLower(t.Name)) + `">`)
		b.WriteString(`<div class="toc-gtitle" title="点击折叠 / 展开该分组">` + html.EscapeString(t.Name) + `<svg class="toc-arrow" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round"><path d="M6 9l6 6 6-6"/></svg></div>`)
		b.WriteString(`<div class="toc-items">`)
		for _, ep := range t.Endpoints {
			b.WriteString(`<a class="toc-item" data-ep="` + html.EscapeString(strings.ToLower(ep.Summary+" "+ep.Path+" "+ep.Method+" "+t.Name)) + `" href="#` + html.EscapeString(ep.OpID) + `"><span class="m-badge m-` + ep.Method + `">` + strings.ToUpper(ep.Method) + `</span>` + html.EscapeString(ep.Summary) + `</a>`)
		}
		b.WriteString(`</div></div>`)
	}
	b.WriteString(`</nav></aside><div class="api-main">`)
	for _, t := range tags {
		b.WriteString(`<h2 class="api-tag" id="tag-` + html.EscapeString(t.Name) + `">` + html.EscapeString(t.Name) + `</h2>`)
		if t.Desc != "" {
			b.WriteString(`<p class="api-tagdesc">` + html.EscapeString(t.Desc) + `</p>`)
		}
		for _, ep := range t.Endpoints {
			writeEndpoint(&b, spec, ep)
		}
	}
	b.WriteString(`</div></div>`)
	return b.String()
}

// buildDocModel paths → 按 tag 分组的文档模型（tag 顺序按 spec.tags 定义，缺省按首现序）。
func buildDocModel(spec map[string]interface{}) []tagDoc {
	paths, _ := spec["paths"].(map[string]interface{})
	opIDs := map[string]bool{}
	byTag := map[string][]endpointDoc{}
	tagOrder := []string{}
	if defined, ok := spec["tags"].([]interface{}); ok {
		for _, t := range defined {
			if tm, ok := t.(map[string]interface{}); ok {
				if name, _ := tm["name"].(string); name != "" {
					tagOrder = append(tagOrder, name)
				}
			}
		}
	}
	sortedPaths := make([]string, 0, len(paths))
	for p := range paths {
		sortedPaths = append(sortedPaths, p)
	}
	sort.Strings(sortedPaths)
	for _, p := range sortedPaths {
		pi, _ := paths[p].(map[string]interface{})
		ops := map[string]interface{}{}
		for k, v := range pi {
			if _, isOp := methodOrder[k]; isOp {
				ops[k] = v
			}
		}
		for m, ov := range ops {
			op, _ := ov.(map[string]interface{})
			ep := endpointDoc{Method: m, Path: p}
			ep.Summary, _ = op["summary"].(string)
			ep.Desc, _ = op["description"].(string)
			ep.OpID, _ = op["operationId"].(string)
			if ep.OpID == "" || opIDs[ep.OpID] {
				ep.OpID = fmt.Sprintf("op-%s-%s", m, strings.ReplaceAll(strings.Trim(p, "/"), "/", "-"))
			}
			opIDs[ep.OpID] = true
			// parameters：path/query/header（字段卡片）
			if params, ok := op["parameters"].([]interface{}); ok {
				for _, pv := range params {
					pm, _ := pv.(map[string]interface{})
					if pm == nil {
						continue
					}
					if ref, _ := pm["$ref"].(string); ref != "" {
						pm = resolveRef(spec, ref)
					}
					fn := paramToField(spec, pm)
					switch pm["in"] {
					case "path":
						ep.PathFields = append(ep.PathFields, fn)
					case "query":
						ep.QueryFields = append(ep.QueryFields, fn)
					case "header":
						ep.HeaderFields = append(ep.HeaderFields, fn)
					}
				}
			}
			// requestBody
			if rb, ok := op["requestBody"].(map[string]interface{}); ok {
				ep.BodyRequired, _ = rb["required"].(bool)
				if content, ok := rb["content"].(map[string]interface{}); ok {
					ep.BodyType = firstMediaType(content)
					if mt, ok := content[ep.BodyType].(map[string]interface{}); ok {
						if schema, ok := mt["schema"].(map[string]interface{}); ok {
							ep.BodySchema = schema
							if ep.BodyType == "application/json" {
								ep.BodyFields = buildFieldTree(spec, schema, nil, 0)
							} else {
								ep.BodyRows = flattenSchema(spec, schema, "", nil, 0)
							}
						}
					}
				}
			}
			// responses
			if resps, ok := op["responses"].(map[string]interface{}); ok {
				codes := make([]string, 0, len(resps))
				for c := range resps {
					codes = append(codes, c)
				}
				sort.Slice(codes, func(i, j int) bool {
					ci, ei := codeNum(codes[i])
					cj, ej := codeNum(codes[j])
					if ei && ej {
						return ci < cj
					}
					if ei != ej {
						return ei // 数字状态码排前，default 等排后
					}
					return codes[i] < codes[j]
				})
				for _, c := range codes {
					rm, _ := resps[c].(map[string]interface{})
					if rm == nil {
						continue
					}
					rd := respDoc{Code: c}
					rd.Desc, _ = rm["description"].(string)
					if ref, _ := rm["$ref"].(string); ref != "" {
						rm = resolveRef(spec, ref)
					}
					rd.ExampleJSON = responseExample(spec, rm)
					ep.Responses = append(ep.Responses, rd)
				}
			}
			// tag 归组（缺省归「其他」）
			tagName := "其他"
			if tlist, ok := op["tags"].([]interface{}); ok && len(tlist) > 0 {
				if tn, _ := tlist[0].(string); tn != "" {
					tagName = tn
				}
			}
			if _, seen := byTag[tagName]; !seen {
				found := false
				for _, n := range tagOrder {
					if n == tagName {
						found = true
						break
					}
				}
				if !found {
					tagOrder = append(tagOrder, tagName)
				}
			}
			byTag[tagName] = append(byTag[tagName], ep)
		}
	}
	// 稳定输出：按 tagOrder
	out := make([]tagDoc, 0, len(tagOrder))
	for _, name := range tagOrder {
		td := tagDoc{Name: name}
		if defined, ok := spec["tags"].([]interface{}); ok {
			for _, t := range defined {
				if tm, ok := t.(map[string]interface{}); ok {
					if n, _ := tm["name"].(string); n == name {
						td.Desc, _ = tm["description"].(string)
					}
				}
			}
		}
		td.Endpoints = byTag[name]
		out = append(out, td)
	}
	return out
}

func codeNum(c string) (int, bool) {
	if len(c) == 3 {
		n := 0
		for _, r := range c {
			if r < '0' || r > '9' {
				return 0, false
			}
			n = n*10 + int(r-'0')
		}
		return n, true
	}
	return 0, false
}

// exampleOf 提取参数/属性的示例值（自身 example → schema.example → $ref 解析）。
func exampleOf(spec map[string]interface{}, m map[string]interface{}) string {
	if v, ok := m["example"]; ok {
		return fmt.Sprintf("%v", v)
	}
	if s, ok := m["schema"].(map[string]interface{}); ok {
		if v, ok := s["example"]; ok {
			return fmt.Sprintf("%v", v)
		}
		if ref, _ := s["$ref"].(string); ref != "" {
			if r := resolveRef(spec, ref); r != nil {
				if v, ok := r["example"]; ok {
					return fmt.Sprintf("%v", v)
				}
			}
		}
	}
	if ref, _ := m["$ref"].(string); ref != "" {
		if r := resolveRef(spec, ref); r != nil {
			if v, ok := r["example"]; ok {
				return fmt.Sprintf("%v", v)
			}
		}
	}
	return ""
}

func firstMediaType(content map[string]interface{}) string {
	for _, mt := range []string{"application/json", "multipart/form-data", "application/x-www-form-urlencoded", "text/plain"} {
		if _, ok := content[mt]; ok {
			return mt
		}
	}
	for mt := range content {
		return mt
	}
	return ""
}

// shortType 参数节点的简短类型标注（openapi 3.0 parameter 直接属性）。
func shortType(m map[string]interface{}) string {
	t, _ := m["type"].(string)
	if t == "" {
		if _, ok := m["schema"]; ok {
			return ""
		}
		return ""
	}
	switch t {
	case "string":
		if enums, ok := m["enum"].([]interface{}); ok && len(enums) > 0 {
			parts := make([]string, 0, len(enums))
			for i, e := range enums {
				if i == 4 {
					parts = append(parts, "…")
					break
				}
				s, _ := e.(string)
				parts = append(parts, s)
			}
			return "string · enum: " + strings.Join(parts, " | ")
		}
		if f, _ := m["format"].(string); f != "" {
			return "string · " + f
		}
	case "integer", "number":
		if f, _ := m["format"].(string); f != "" {
			return t + " · " + f
		}
	case "array":
		items, _ := m["items"].(map[string]interface{})
		it := "string"
		if items != nil {
			if s, _ := items["type"].(string); s != "" {
				it = s
			}
		}
		return t + "<" + it + ">"
	}
	return t
}

// resolveRef 解析本地引用 "#/components/schemas/X"。
func resolveRef(spec map[string]interface{}, ref string) map[string]interface{} {
	if !strings.HasPrefix(ref, "#/") {
		return nil
	}
	cur := spec
	for _, seg := range strings.Split(strings.TrimPrefix(ref, "#/"), "/") {
		next, ok := cur[seg].(map[string]interface{})
		if !ok {
			return nil
		}
		cur = next
	}
	return cur
}

const maxSchemaDepth = 4

// flattenSchema schema（或 $ref）平铺为参数表行：object 属性下钻，数组标 <T>。
func flattenSchema(spec map[string]interface{}, node map[string]interface{}, prefix string, required []interface{}, depth int) []paramRow {
	if node == nil || depth > maxSchemaDepth {
		return nil
	}
	if ref, _ := node["$ref"].(string); ref != "" {
		return flattenSchema(spec, resolveRef(spec, ref), prefix, required, depth)
	}
	t, _ := node["type"].(string)
	switch t {
	case "object":
		var rows []paramRow
		props, _ := node["properties"].(map[string]interface{})
		keys := make([]string, 0, len(props))
		for k := range props {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		for _, k := range keys {
			pv, _ := props[k].(map[string]interface{})
			if pv == nil {
				continue
			}
			if ref, _ := pv["$ref"].(string); ref != "" {
				pv = resolveRef(spec, ref)
				if pv == nil {
					continue
				}
			}
			row := paramRow{Name: prefix + k, Desc: descOf(pv), Example: exampleOf(spec, pv)}
			row.Required = containsString(required, k)
			pt, _ := pv["type"].(string)
			switch pt {
			case "object":
				// 内联 object：有 properties 则下钻，否则单行
				if sub, _ := pv["properties"].(map[string]interface{}); len(sub) > 0 {
					rows = append(rows, paramRow{Name: row.Name, Type: "object", Desc: row.Desc, Required: row.Required})
					var subReq []interface{}
					if r, ok := pv["required"].([]interface{}); ok {
						subReq = r
					}
					rows = append(rows, flattenSchema(spec, pv, prefix+k+".", subReq, depth+1)...)
					continue
				}
				row.Type = "object"
			case "array":
				row.Type = "array"
				if items, ok := pv["items"].(map[string]interface{}); ok {
					if ref, _ := items["$ref"].(string); ref != "" {
						items = resolveRef(spec, ref)
					}
					if items != nil {
						if it, _ := items["type"].(string); it == "object" {
							var subReq []interface{}
							if r, ok := items["required"].([]interface{}); ok {
								subReq = r
							}
							rows = append(rows, flattenSchema(spec, items, prefix+k+"[].", subReq, depth+1)...)
							continue
						}
					}
				}
			default:
				row.Type = shortType(pv)
			}
			rows = append(rows, row)
		}
		return rows
	case "array":
		if items, ok := node["items"].(map[string]interface{}); ok {
			return flattenSchema(spec, items, prefix, required, depth+1)
		}
	}
	// 根级原始类型：单行
	row := paramRow{Name: prefix, Type: shortType(node), Desc: descOf(node)}
	return []paramRow{row}
}

func descOf(m map[string]interface{}) string {
	d, _ := m["description"].(string)
	return d
}

func containsString(list []interface{}, s string) bool {
	for _, v := range list {
		if vs, _ := v.(string); vs == s {
			return true
		}
	}
	return false
}

// responseExample 响应对象 → 美化示例 JSON（examples.value 优先，其次 schema 生成）。
func responseExample(spec map[string]interface{}, resp map[string]interface{}) string {
	if content, ok := resp["content"].(map[string]interface{}); ok {
		mt := firstMediaType(content)
		if media, ok := content[mt].(map[string]interface{}); ok {
			if exs, ok := media["examples"].(map[string]interface{}); ok {
				for _, ev := range exs {
					em, _ := ev.(map[string]interface{})
					if em != nil {
						if v, ok := em["value"]; ok {
							return prettyJSON(v)
						}
					}
				}
			}
			if ex, ok := media["example"]; ok {
				return prettyJSON(ex)
			}
			if schema, ok := media["schema"].(map[string]interface{}); ok {
				return prettyJSON(genExample(spec, schema, 0))
			}
		}
	}
	return ""
}

func prettyJSON(v interface{}) string {
	b, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return ""
	}
	return string(b)
}

// genExample 由 schema 合成示例值（example 字段优先，enum 取首项，按类型兜底）。
func genExample(spec map[string]interface{}, node map[string]interface{}, depth int) interface{} {
	if node == nil || depth > 4 {
		return nil
	}
	if ref, _ := node["$ref"].(string); ref != "" {
		return genExample(spec, resolveRef(spec, ref), depth)
	}
	if ex, ok := node["example"]; ok {
		return ex
	}
	if enums, ok := node["enum"].([]interface{}); ok && len(enums) > 0 {
		return enums[0]
	}
	switch t, _ := node["type"].(string); t {
	case "object":
		out := map[string]interface{}{}
		props, _ := node["properties"].(map[string]interface{})
		keys := make([]string, 0, len(props))
		for k := range props {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		for _, k := range keys {
			pv, _ := props[k].(map[string]interface{})
			out[k] = genExample(spec, pv, depth+1)
		}
		return out
	case "array":
		var items map[string]interface{}
		if iv, ok := node["items"].(map[string]interface{}); ok {
			items = iv
		}
		return []interface{}{genExample(spec, items, depth+1)}
	case "boolean":
		return true
	case "integer", "number":
		if f, _ := node["format"].(string); t == "integer" && f == "int64" {
			return json.Number("7531236300490256384")
		}
		return json.Number("0")
	case "string":
		switch f, _ := node["format"].(string); f {
		case "date-time":
			return "2026-12-15T08:00:00Z"
		case "date":
			return "2026-12-15"
		}
		if maxL := node["maxLength"]; maxL != nil {
			return "text"
		}
		return "string"
	}
	return nil
}

// writeEndpoint 渲染单个端点区块：标题/描述 → 左栏（URL 卡 + 字段卡片 + Responses）/ 右栏（sticky cURL 窗体）。
func writeEndpoint(b *strings.Builder, spec map[string]interface{}, ep endpointDoc) {
	b.WriteString(`<section class="ep" id="` + html.EscapeString(ep.OpID) + `" data-ep="` + html.EscapeString(strings.ToLower(ep.Summary+" "+ep.Path+" "+ep.Method)) + `">`)
	b.WriteString(`<h3>` + html.EscapeString(ep.Summary) + `</h3>`)
	if ep.Desc != "" {
		b.WriteString(`<p class="ep-desc">` + html.EscapeString(ep.Desc) + `</p>`)
	}
	// 左右双栏：左=文档流（URL 卡 + 字段卡片 + Responses），右=sticky cURL 窗体
	b.WriteString(`<div class="ep-cols"><div class="ep-left">`)
	// URL 卡片（灰底容器 + 白卡：徽章+路径 / 下方服务域名小字）
	b.WriteString(`<div class="ep-cardwrap"><div class="ep-card"><div class="ep-card-main"><span class="m-badge m-` + ep.Method + `">` + strings.ToUpper(ep.Method) + `</span> <code class="ep-url">` + html.EscapeString(ep.Path) + `</code></div><div class="ep-base">` + html.EscapeString(curlBaseURL) + `</div></div></div>`)

	writeFieldSection(b, "Path Parameters", "", false, ep.PathFields)
	writeFieldSection(b, "Query Parameters", "", false, ep.QueryFields)
	writeFieldSection(b, "Header Parameters", "", false, ep.HeaderFields)
	if len(ep.BodyFields) > 0 {
		writeFieldSection(b, "Request Body", ep.BodyType, ep.BodyRequired, ep.BodyFields)
	} else if len(ep.BodyRows) > 0 || ep.BodyType != "" {
		b.WriteString(`<div class="sec-title">Request Body <span class="ct-tag">` + html.EscapeString(ep.BodyType) + `</span>`)
		if ep.BodyRequired {
			b.WriteString(`<span class="req-tag">required</span>`)
		}
		b.WriteString(`</div>`)
		writeParamTable(b, "", ep.BodyRows)
	}
	if len(ep.Responses) > 0 {
		b.WriteString(`<div class="sec-title">Responses</div>`)
		for _, r := range ep.Responses {
			cls := "r2xx"
			if strings.HasPrefix(r.Code, "4") {
				cls = "r4xx"
			} else if strings.HasPrefix(r.Code, "5") {
				cls = "r5xx"
			}
			b.WriteString(`<div class="resp"><span class="rbadge ` + cls + `">` + html.EscapeString(r.Code) + `</span><span class="resp-desc">` + html.EscapeString(r.Desc) + `</span></div>`)
			if r.ExampleJSON != "" {
				b.WriteString(`<pre class="codeblock">` + html.EscapeString(r.ExampleJSON) + `</pre>`)
			}
		}
	}
	b.WriteString(`</div><div class="ep-right">`)
	// cURL 请求窗体（sticky 悬浮：标题栏徽章+URL+cURL 标签+复制按钮，深色代码区，附首个 2xx 示例响应）
	if fullURL, curl := genCurl(spec, ep); curl != "" {
		var cw strings.Builder
		cw.WriteString(`<div class="cw"><div class="cw-head">`)
		cw.WriteString(`<span class="m-badge m-` + ep.Method + `">` + strings.ToUpper(ep.Method) + `</span>`)
		cw.WriteString(`<code class="cw-url">` + html.EscapeString(fullURL) + `</code>`)
		cw.WriteString(`<span class="cw-chip">cURL</span>`)
		cw.WriteString(`<button type="button" class="cw-chip cw-copy" data-copy="1">复制</button>`)
		cw.WriteString(`</div><pre class="cw-code">` + html.EscapeString(curl) + `</pre>`)
		for _, r := range ep.Responses {
			if strings.HasPrefix(r.Code, "2") && r.ExampleJSON != "" {
				cw.WriteString(`<div class="cw-resp-head"><span class="rbadge r2xx">` + html.EscapeString(r.Code) + `</span><span class="resp-desc">示例响应</span><span class="cw-chip">application/json</span></div>`)
				cw.WriteString(`<pre class="cw-code">` + html.EscapeString(r.ExampleJSON) + `</pre>`)
				break
			}
		}
		cw.WriteString(`</div>`)
		b.WriteString(cw.String())
	}
	b.WriteString(`</div></div>`)
	b.WriteString(`</section>`)
}

// paramToField path/query/header 参数（标量）→ 字段卡片节点。
func paramToField(spec map[string]interface{}, pm map[string]interface{}) *fieldNode {
	if pm == nil {
		return nil
	}
	name, _ := pm["name"].(string)
	required, _ := pm["required"].(bool)
	return &fieldNode{
		Name:     name,
		Type:     shortType(pm),
		Desc:     descOf(pm),
		Example:  exampleOf(spec, pm),
		Required: required,
	}
}

// buildFieldTree schema（或 $ref）→ 字段卡片树：object/array 的子结构递归为 Children。
func buildFieldTree(spec map[string]interface{}, node map[string]interface{}, required []interface{}, depth int) []*fieldNode {
	if node == nil || depth > maxSchemaDepth {
		return nil
	}
	if ref, _ := node["$ref"].(string); ref != "" {
		return buildFieldTree(spec, resolveRef(spec, ref), required, depth)
	}
	t, _ := node["type"].(string)
	switch t {
	case "object":
		props, _ := node["properties"].(map[string]interface{})
		keys := make([]string, 0, len(props))
		for k := range props {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		var out []*fieldNode
		for _, k := range keys {
			pv, _ := props[k].(map[string]interface{})
			if pv == nil {
				continue
			}
			if ref, _ := pv["$ref"].(string); ref != "" {
				pv = resolveRef(spec, ref)
				if pv == nil {
					continue
				}
			}
			fn := &fieldNode{
				Name:     k,
				Desc:     descOf(pv),
				Example:  exampleOf(spec, pv),
				Required: containsString(required, k),
			}
			switch pt, _ := pv["type"].(string); pt {
			case "object":
				fn.Type = "object"
				if sub, _ := pv["properties"].(map[string]interface{}); len(sub) > 0 {
					var subReq []interface{}
					if r, ok := pv["required"].([]interface{}); ok {
						subReq = r
					}
					fn.Children = buildFieldTree(spec, pv, subReq, depth+1)
				}
			case "array":
				fn.Type = shortType(pv)
				if items, ok := pv["items"].(map[string]interface{}); ok {
					if ref, _ := items["$ref"].(string); ref != "" {
						items = resolveRef(spec, ref)
					}
					if it, _ := items["type"].(string); it == "object" {
						var subReq []interface{}
						if r, ok := items["required"].([]interface{}); ok {
							subReq = r
						}
						fn.Children = buildFieldTree(spec, items, subReq, depth+1)
					}
				}
			default:
				fn.Type = shortType(pv)
			}
			out = append(out, fn)
		}
		return out
	case "array":
		fn := &fieldNode{Type: shortType(node), Desc: descOf(node), Example: exampleOf(spec, node)}
		if items, ok := node["items"].(map[string]interface{}); ok {
			if ref, _ := items["$ref"].(string); ref != "" {
				items = resolveRef(spec, ref)
			}
			if it, _ := items["type"].(string); it == "object" {
				fn.Children = buildFieldTree(spec, items, nil, depth+1)
			}
		}
		return []*fieldNode{fn}
	}
	return []*fieldNode{{Type: shortType(node), Desc: descOf(node), Example: exampleOf(spec, node)}}
}

// writeFieldSection 字段区标题 + 卡片组。
func writeFieldSection(b *strings.Builder, title, typeTag string, required bool, nodes []*fieldNode) {
	if len(nodes) == 0 {
		return
	}
	b.WriteString(`<div class="sec-title">` + html.EscapeString(title))
	if typeTag != "" {
		b.WriteString(` <span class="ct-tag">` + html.EscapeString(typeTag) + `</span>`)
	}
	if required {
		b.WriteString(`<span class="req-tag">required</span>`)
	}
	b.WriteString(`</div><div class="fields">`)
	for _, n := range nodes {
		if n != nil {
			writeFieldNode(b, n)
		}
	}
	b.WriteString(`</div>`)
}

// writeFieldNode 单个字段卡片（名称/类型/必须 + 说明 + 示例 chip + 嵌套子卡片）。
func writeFieldNode(b *strings.Builder, n *fieldNode) {
	b.WriteString(`<div class="field"><div class="f-head">`)
	b.WriteString(`<code class="f-name">` + html.EscapeString(n.Name) + `</code>`)
	b.WriteString(`<span class="f-type">` + html.EscapeString(n.Type) + `</span>`)
	if n.Required {
		b.WriteString(`<span class="f-req">必须</span>`)
	} else {
		b.WriteString(`<span class="f-opt">可选</span>`)
	}
	b.WriteString(`</div>`)
	if n.Desc != "" {
		b.WriteString(`<div class="f-desc">` + html.EscapeString(n.Desc) + `</div>`)
	}
	if n.Example != "" {
		b.WriteString(`<div class="f-example">示例: <code>` + html.EscapeString(n.Example) + `</code></div>`)
	}
	if len(n.Children) > 0 {
		b.WriteString(`<div class="f-children">`)
		for _, c := range n.Children {
			if c != nil {
				writeFieldNode(b, c)
			}
		}
		b.WriteString(`</div>`)
	}
	b.WriteString(`</div>`)
}

func writeParamTable(b *strings.Builder, title string, rows []paramRow) {
	if len(rows) == 0 {
		return
	}
	if title != "" {
		b.WriteString(`<div class="sec-title">` + html.EscapeString(title) + `</div>`)
	}
	b.WriteString(`<table class="ptable"><thead><tr><th>参数</th><th>类型</th><th>必填</th><th>说明</th></tr></thead><tbody>`)
	for _, r := range rows {
		req := `<span class="opt">否</span>`
		if r.Required {
			req = `<span class="rq">是</span>`
		}
		name := r.Name
		if name == "" {
			name = "body"
		}
		b.WriteString(`<tr><td><code class="pname">` + html.EscapeString(name) + `</code></td><td class="ptype">` + html.EscapeString(r.Type) + `</td><td>` + req + `</td><td class="pdesc">` + html.EscapeString(r.Desc) + `</td></tr>`)
	}
	b.WriteString(`</tbody></table>`)
}

// curlBaseURL cURL 示例中的服务地址（自建实例在页面上提示替换）。
const curlBaseURL = "https://litmus.example.com"

// genCurl 由端点模型合成 cURL 请求示例（示例值取 spec 的 example，body 由 schema 合成）。
// 返回（含 query 的完整示例 URL, curl 命令文本）。
func genCurl(spec map[string]interface{}, ep endpointDoc) (string, string) {
	url := curlBaseURL + ep.Path
	for _, p := range ep.PathFields {
		v := p.Example
		if v == "" {
			v = "1"
		}
		url = strings.ReplaceAll(url, "{"+p.Name+"}", v)
	}
	qs := make([]string, 0, len(ep.QueryFields))
	for _, p := range ep.QueryFields {
		if !p.Required {
			continue // 示例只带必填查询参数
		}
		v := p.Example
		if v == "" {
			v = "xxx"
		}
		qs = append(qs, p.Name+"="+v)
	}
	if len(qs) > 0 {
		url += "?" + strings.Join(qs, "&")
	}

	var lines []string
	if ep.Method == "get" {
		lines = append(lines, "curl '"+url+"' \\")
	} else {
		lines = append(lines, "curl -X "+strings.ToUpper(ep.Method)+" '"+url+"' \\")
	}
	lines = append(lines, "  -H 'Authorization: Bearer litmus_xxx' \\")

	switch {
	case ep.BodyType == "application/json" && ep.BodySchema != nil:
		lines = append(lines, "  -H 'Content-Type: application/json' \\")
		body := prettyJSON(genExample(spec, ep.BodySchema, 0))
		if body != "" && body != "null" {
			// 压成单行 JSON（多行 JSON 在 shell 续行中需逐行转义，单行最稳）
			var compacted bytes.Buffer
			if json.Compact(&compacted, []byte(body)) == nil {
				body = compacted.String()
			}
			lines = append(lines, "  -d '"+body+"'")
		}
	case ep.BodyType == "multipart/form-data":
		lines = append(lines, "  -H 'Content-Type: multipart/form-data' \\")
		for _, r := range ep.BodyRows {
			if strings.Contains(r.Type, "binary") {
				lines = append(lines, "  -F '"+r.Name+"=@文件.png'")
				continue
			}
			v := r.Example
			if v == "" {
				v = r.Name
			}
			lines = append(lines, "  -F '"+r.Name+"="+v+"'")
		}
	case len(ep.BodyRows) > 0 || ep.BodyType != "":
		lines = append(lines, "  -H 'Content-Type: "+ep.BodyType+"' \\")
		lines = append(lines, "  -d '...'")
	default:
		// 无 body：去掉上一行的续行符
		lines[len(lines)-1] = strings.TrimSuffix(lines[len(lines)-1], " \\")
	}
	// 尾行去掉续行符
	last := len(lines) - 1
	lines[last] = strings.TrimSuffix(lines[last], " \\")
	return url, strings.Join(lines, "\n")
}
