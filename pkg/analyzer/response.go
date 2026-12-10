package analyzer

import (
	"fmt"
	"go/ast"
	"go/token"
	"net/http"
	"strconv"
	"strings"

	"github.com/devenock/specyl/pkg/models"
)

var httpStatusConstants = map[string]int{
	"StatusContinue": 100, "StatusSwitchingProtocols": 101, "StatusProcessing": 102,
	"StatusOK": 200, "StatusCreated": 201, "StatusAccepted": 202,
	"StatusNonAuthoritativeInfo": 203, "StatusNoContent": 204, "StatusResetContent": 205,
	"StatusPartialContent": 206, "StatusMultiStatus": 207, "StatusAlreadyReported": 208,
	"StatusIMUsed":          226,
	"StatusMultipleChoices": 300, "StatusMovedPermanently": 301, "StatusFound": 302,
	"StatusSeeOther": 303, "StatusNotModified": 304, "StatusUseProxy": 305,
	"StatusTemporaryRedirect": 307, "StatusPermanentRedirect": 308,
	"StatusBadRequest": 400, "StatusUnauthorized": 401, "StatusPaymentRequired": 402,
	"StatusForbidden": 403, "StatusNotFound": 404, "StatusMethodNotAllowed": 405,
	"StatusNotAcceptable": 406, "StatusProxyAuthRequired": 407, "StatusRequestTimeout": 408,
	"StatusConflict": 409, "StatusGone": 410, "StatusLengthRequired": 411,
	"StatusPreconditionFailed": 412, "StatusRequestEntityTooLarge": 413,
	"StatusRequestURITooLong": 414, "StatusUnsupportedMediaType": 415,
	"StatusRequestedRangeNotSatisfiable": 416, "StatusExpectationFailed": 417,
	"StatusTeapot": 418, "StatusMisdirectedRequest": 421, "StatusUnprocessableEntity": 422,
	"StatusLocked": 423, "StatusFailedDependency": 424, "StatusTooEarly": 425,
	"StatusUpgradeRequired": 426, "StatusPreconditionRequired": 428,
	"StatusTooManyRequests": 429, "StatusRequestHeaderFieldsTooLarge": 431,
	"StatusUnavailableForLegalReasons": 451,
	"StatusInternalServerError":        500, "StatusNotImplemented": 501, "StatusBadGateway": 502,
	"StatusServiceUnavailable": 503, "StatusGatewayTimeout": 504,
	"StatusHTTPVersionNotSupported": 505, "StatusVariantAlsoNegotiates": 506,
	"StatusInsufficientStorage": 507, "StatusLoopDetected": 508,
	"StatusNotExtended": 510, "StatusNetworkAuthenticationRequired": 511,
}

func statusDescription(status int) string {
	if text := http.StatusText(status); text != "" {
		return text
	}
	return fmt.Sprintf("Response %d", status)
}

// resolveStatusCode resolves an int literal or an http./fiber. status constant.
func resolveStatusCode(expr ast.Expr) (int, bool) {
	switch e := expr.(type) {
	case *ast.BasicLit:
		if e.Kind != token.INT {
			return 0, false
		}
		n, err := strconv.Atoi(e.Value)
		return n, err == nil && n >= 100 && n <= 599
	case *ast.SelectorExpr:
		pkgIdent, ok := e.X.(*ast.Ident)
		if !ok || (pkgIdent.Name != "http" && pkgIdent.Name != "fiber") {
			return 0, false
		}
		code, ok := httpStatusConstants[e.Sel.Name]
		return code, ok
	}
	return 0, false
}

// bound is an expression together with the scope it must be evaluated in. Helper delegation
// substitutes a callee's parameters with the caller's arguments, which live in the caller's scope.
type bound struct {
	expr  ast.Expr
	scope *funcScope
}

type responseCtx struct {
	hf        *handlerFunc
	hp        handlerParams
	subst     map[string]bound
	headers   []headerSet              // response headers set in this function
	inherited map[string]models.Header // set by the caller before it delegated to this helper
}

// headerSet is a response header assignment (w.Header().Set("Location", u)) and the block it
// governs: it applies to responses written after it in that block or its nested blocks.
type headerSet struct {
	name     string
	schema   models.Schema
	value    ast.Expr
	pos, end token.Pos
}

// arg resolves an expression appearing in the current function, following substituted parameters.
func (rc *responseCtx) arg(e ast.Expr) bound {
	if id, ok := e.(*ast.Ident); ok {
		if b, ok := rc.subst[id.Name]; ok {
			return b
		}
	}
	return bound{e, rc.hf.scope}
}

// inferResponses collects every response a handler (and the helpers it calls) can write.
func (a *Analyzer) inferResponses(hf *handlerFunc, hp handlerParams) map[int]models.Response {
	responses := make(map[int]models.Response)
	a.collectResponses(&responseCtx{hf: hf, hp: hp}, responses, 0)
	if t := a.signatureResponseType(hf, hp); t.ok() {
		if _, has := responses[200]; !has {
			responses[200] = jsonResponse(200, a.typeSchema(t.file, t.expr))
		}
	}
	return responses
}

func jsonResponse(status int, schema models.Schema) models.Response {
	return mediaResponse(status, mediaJSON, schema)
}

func mediaResponse(status int, media string, schema models.Schema) models.Response {
	return models.Response{
		Description: statusDescription(status),
		Content:     map[string]models.Content{media: {Schema: schema}},
	}
}

func statusOnly(status int) models.Response {
	return models.Response{Description: statusDescription(status)}
}

var binarySchema = models.Schema{Type: "string", Format: "binary"}

// mediaSchema is what can be said about a body from its content type alone.
func mediaSchema(media string) models.Schema {
	switch {
	case media == mediaJSON || strings.HasSuffix(media, "+json") || media == mediaXML || strings.HasSuffix(media, "+xml") || media == mediaYAML:
		return models.Schema{} // structured, but the shape isn't known from raw bytes
	case strings.HasPrefix(media, "text/"):
		return models.Schema{Type: "string"}
	}
	return binarySchema
}

// mediaTypeOf normalizes a Content-Type value ("text/html; charset=utf-8" -> "text/html").
func mediaTypeOf(ct string) string {
	if i := strings.IndexByte(ct, ';'); i >= 0 {
		ct = ct[:i]
	}
	return strings.ToLower(strings.TrimSpace(ct))
}

// record merges a response into the map: content types and headers accumulate per status, and a
// recognized schema beats an unknown ({}) one for the same media type.
func record(responses map[int]models.Response, status int, r models.Response) {
	existing, ok := responses[status]
	if !ok {
		responses[status] = r
		return
	}
	for media, c := range r.Content {
		if existing.Content == nil {
			existing.Content = make(map[string]models.Content)
		}
		if ec, has := existing.Content[media]; !has || isEmptySchema(ec.Schema) && !isEmptySchema(c.Schema) {
			existing.Content[media] = c
		}
	}
	for name, h := range r.Headers {
		if existing.Headers == nil {
			existing.Headers = make(map[string]models.Header)
		}
		if _, has := existing.Headers[name]; !has {
			existing.Headers[name] = h
		}
	}
	responses[status] = existing
}

// record stores a response written by the call at node, with the headers in effect there.
func (rc *responseCtx) record(responses map[int]models.Response, at ast.Node, status int, r models.Response) {
	if h := rc.headersAt(at.Pos()); len(h) > 0 {
		r.Headers = h
	}
	record(responses, status, r)
}

// headersAt returns the response headers in effect at pos (Content-Type and Content-Length are
// expressed by the media type instead).
func (rc *responseCtx) headersAt(pos token.Pos) map[string]models.Header {
	out := make(map[string]models.Header, len(rc.inherited))
	for k, v := range rc.inherited {
		out[k] = v
	}
	for _, h := range rc.headers {
		if h.pos < pos && pos < h.end && !isEntityHeader(h.name) {
			out[http.CanonicalHeaderKey(h.name)] = models.Header{Schema: h.schema}
		}
	}
	return out
}

// contentTypeAt returns the Content-Type set by the latest assignment in effect at pos, if any.
func (rc *responseCtx) contentTypeAt(pos token.Pos) string {
	ct := ""
	var at token.Pos
	for _, h := range rc.headers {
		if strings.EqualFold(h.name, "Content-Type") && h.pos < pos && pos < h.end && h.pos > at {
			if v, ok := rc.hf.scope.p.stringValue(rc.hf.file, h.value, 0); ok {
				ct, at = mediaTypeOf(v), h.pos
			}
		}
	}
	return ct
}

func isEntityHeader(name string) bool {
	return strings.EqualFold(name, "Content-Type") || strings.EqualFold(name, "Content-Length")
}

// scanHeaderSets finds the response headers a function sets and the block each one governs.
func (a *Analyzer) scanHeaderSets(rc *responseCtx) {
	var stack []ast.Node
	ast.Inspect(rc.hf.body, func(n ast.Node) bool {
		if n == nil {
			stack = stack[:len(stack)-1]
			return true
		}
		if _, isLit := n.(*ast.FuncLit); isLit {
			return false
		}
		stack = append(stack, n)
		call, ok := n.(*ast.CallExpr)
		if !ok {
			return true
		}
		nameExpr, value, ok := responseHeaderSet(call, rc.hp)
		if !ok {
			return true
		}
		name, ok := rc.hf.scope.p.stringValue(rc.hf.file, rc.arg(nameExpr).expr, 0)
		if !ok || name == "" {
			return true
		}
		end := rc.hf.body.End()
		for i := len(stack) - 1; i >= 0; i-- {
			switch b := stack[i].(type) {
			case *ast.BlockStmt, *ast.CaseClause, *ast.CommClause:
				end = b.End()
			default:
				continue
			}
			break
		}
		rc.headers = append(rc.headers, headerSet{name: name, schema: headerValueSchema(value), value: value, pos: call.Pos(), end: end})
		return true
	})
}

// responseHeaderSet matches the ways handlers set a response header:
// w.Header().Set/Add (net/http, gin c.Writer.Header(), echo c.Response().Header()),
// gin c.Header(k, v), fiber c.Set/Append(k, v) and fiber c.Response().Header.Set(k, v).
func responseHeaderSet(call *ast.CallExpr, hp handlerParams) (name, value ast.Expr, ok bool) {
	sel, isSel := call.Fun.(*ast.SelectorExpr)
	if !isSel || len(call.Args) != 2 {
		return nil, nil, false
	}
	switch sel.Sel.Name {
	case "Set", "Add":
		switch x := sel.X.(type) {
		case *ast.CallExpr: // ....Header().Set
			if hs, ok := x.Fun.(*ast.SelectorExpr); ok && hs.Sel.Name == "Header" { // r.Header is a field, so Header() is the response
				return call.Args[0], call.Args[1], true
			}
		case *ast.SelectorExpr: // fiber: c.Response().Header.Set
			if inner, ok := x.X.(*ast.CallExpr); ok && x.Sel.Name == "Header" && calleeBaseName(inner.Fun) == "Response" {
				return call.Args[0], call.Args[1], true
			}
		}
		if sel.Sel.Name == "Set" && hp.style == styleFiber && isIdentNamed(sel.X, hp.ctx) {
			return call.Args[0], call.Args[1], true
		}
	case "Header":
		if hp.style == styleGin && isIdentNamed(sel.X, hp.ctx) {
			return call.Args[0], call.Args[1], true
		}
	case "Append":
		if hp.style == styleFiber && isIdentNamed(sel.X, hp.ctx) {
			return call.Args[0], call.Args[1], true
		}
	}
	return nil, nil, false
}

func headerValueSchema(value ast.Expr) models.Schema {
	if call, ok := value.(*ast.CallExpr); ok {
		switch calleeText(call.Fun) {
		case "strconv.Itoa", "strconv.FormatInt", "strconv.FormatUint":
			return models.Schema{Type: "integer"}
		case "strconv.FormatBool":
			return models.Schema{Type: "boolean"}
		}
	}
	return models.Schema{Type: "string"}
}

func (a *Analyzer) collectResponses(rc *responseCtx, responses map[int]models.Response, depth int) {
	a.scanHeaderSets(rc)
	switch rc.hp.style {
	case styleNetHTTP:
		a.netHTTPResponses(rc, responses)
	case styleGin, styleEcho, styleFiber:
		ast.Inspect(rc.hf.body, func(n ast.Node) bool {
			switch x := n.(type) {
			case *ast.FuncLit:
				return false // goroutines/callbacks don't write this response
			case *ast.CallExpr:
				a.frameworkResponse(rc, x, responses)
			}
			return true
		})
	default:
		return
	}
	if depth >= 2 {
		return
	}
	// Response helpers: respondJSON(w, 200, v), utils.Error(c, 400, err), h.ok(c, data)
	ast.Inspect(rc.hf.body, func(n ast.Node) bool {
		if _, isLit := n.(*ast.FuncLit); isLit {
			return false
		}
		call, ok := n.(*ast.CallExpr)
		if !ok || (!passesWriterOrCtx(call, rc.hp) && !receiverWrapsCtx(call, rc.hp, rc.hf.scope)) {
			return true
		}
		targets := rc.hf.scope.resolveCallee(call.Fun)
		if len(targets) != 1 {
			return true
		}
		sub := a.handlerFromDecl(targets[0])
		if sub == nil || sub.fi == rc.hf.fi && sub.name == rc.hf.name {
			return true
		}
		subst := make(map[string]bound)
		for i, name := range flattenParamNames(sub.ftype.Params) {
			if name != "" && i < len(call.Args) {
				subst[name] = rc.arg(call.Args[i])
			}
		}
		a.collectResponses(&responseCtx{
			hf: sub, hp: a.delegateParams(sub, call, rc.hp), subst: subst, inherited: rc.headersAt(call.Pos()),
		}, responses, depth+1)
		return true
	})
}

// receiverWrapsCtx matches a method call on a struct built around the
// handler's context: appG := app.Gin{C: c}; appG.Response(...).
func receiverWrapsCtx(call *ast.CallExpr, hp handlerParams, scope *funcScope) bool {
	sel, ok := call.Fun.(*ast.SelectorExpr)
	if !ok || hp.ctx == "" {
		return false
	}
	recv := sel.X
	if id, ok := recv.(*ast.Ident); ok && scope != nil {
		if v, ok := scope.values[id.Name]; ok {
			recv = v
		}
	}
	if u, ok := recv.(*ast.UnaryExpr); ok {
		recv = u.X
	}
	lit, ok := recv.(*ast.CompositeLit)
	if !ok {
		return false
	}
	for _, elt := range lit.Elts {
		if kv, ok := elt.(*ast.KeyValueExpr); ok {
			elt = kv.Value
		}
		if isIdentNamed(elt, hp.ctx) {
			return true
		}
	}
	return false
}

func passesWriterOrCtx(call *ast.CallExpr, hp handlerParams) bool {
	for _, arg := range call.Args {
		if id, ok := arg.(*ast.Ident); ok && id.Name != "" && (id.Name == hp.ctx || id.Name == hp.writer) {
			return true
		}
	}
	return false
}

// frameworkResponse recognizes one gin/echo/fiber response-writing call.
func (a *Analyzer) frameworkResponse(rc *responseCtx, call *ast.CallExpr, responses map[int]models.Response) {
	sel, ok := call.Fun.(*ast.SelectorExpr)
	if !ok {
		return
	}
	method := sel.Sel.Name
	args := call.Args
	put := func(status int, r models.Response) { rc.record(responses, call, status, r) }
	withStatus := func(i int, build func(status int) models.Response) {
		if len(args) > i {
			if status, ok := a.statusOf(rc, args[i]); ok {
				put(status, build(status))
			}
		}
	}
	body := func(i int) models.Schema {
		if len(args) > i {
			return a.bodySchema(rc.arg(args[i]))
		}
		return models.Schema{}
	}
	mediaArg := func(i int) string {
		if len(args) > i {
			if v, ok := rc.hf.scope.p.stringValue(rc.hf.file, rc.arg(args[i]).expr, 0); ok && v != "" {
				return mediaTypeOf(v)
			}
		}
		return mediaBinary
	}

	// echo.NewHTTPError(404, "msg") / fiber.NewError(404, "msg")
	if q, ok := sel.X.(*ast.Ident); ok && len(args) >= 1 {
		ipath := rc.hf.file.imports[q.Name]
		if method == "NewHTTPError" && strings.HasPrefix(ipath, "github.com/labstack/echo") {
			// Echo's default error handler writes {"message": <msg>}.
			msg := models.Schema{}
			if len(args) >= 2 {
				if _, ok := rc.hf.scope.p.stringValue(rc.hf.file, rc.arg(args[1]).expr, 0); ok {
					msg = models.Schema{Type: "string"}
				}
			}
			withStatus(0, func(s int) models.Response {
				return jsonResponse(s, models.Schema{Type: "object", Properties: map[string]models.Schema{"message": msg}})
			})
			return
		}
		if method == "NewError" && strings.HasPrefix(ipath, "github.com/gofiber/fiber") {
			withStatus(0, func(s int) models.Response {
				return mediaResponse(s, mediaText, models.Schema{Type: "string"})
			})
			return
		}
	}

	onCtx := isIdentNamed(sel.X, rc.hp.ctx)
	switch rc.hp.style {
	case styleGin:
		if !onCtx {
			return
		}
		switch method {
		case "JSON", "IndentedJSON", "PureJSON", "SecureJSON", "AsciiJSON", "AbortWithStatusJSON", "JSONP":
			withStatus(0, func(s int) models.Response { return jsonResponse(s, body(1)) })
		case "XML":
			withStatus(0, func(s int) models.Response { return mediaResponse(s, mediaXML, body(1)) })
		case "YAML":
			withStatus(0, func(s int) models.Response { return mediaResponse(s, mediaYAML, body(1)) })
		case "String":
			withStatus(0, func(s int) models.Response { return mediaResponse(s, mediaText, models.Schema{Type: "string"}) })
		case "HTML":
			withStatus(0, func(s int) models.Response { return mediaResponse(s, mediaHTML, models.Schema{Type: "string"}) })
		case "Data":
			withStatus(0, func(s int) models.Response { m := mediaArg(1); return mediaResponse(s, m, mediaSchema(m)) })
		case "DataFromReader":
			withStatus(0, func(s int) models.Response { m := mediaArg(2); return mediaResponse(s, m, mediaSchema(m)) })
		case "ProtoBuf":
			withStatus(0, func(s int) models.Response { return mediaResponse(s, "application/x-protobuf", binarySchema) })
		case "File", "FileAttachment", "FileFromFS":
			put(200, mediaResponse(200, mediaBinary, binarySchema))
		case "Redirect", "Status", "AbortWithStatus", "AbortWithError":
			withStatus(0, statusOnly)
		}
	case styleEcho:
		if !onCtx {
			return
		}
		switch method {
		case "JSON", "JSONPretty", "JSONP":
			withStatus(0, func(s int) models.Response { return jsonResponse(s, body(1)) })
		case "JSONBlob":
			withStatus(0, func(s int) models.Response { return jsonResponse(s, models.Schema{}) })
		case "XML", "XMLPretty":
			withStatus(0, func(s int) models.Response { return mediaResponse(s, mediaXML, body(1)) })
		case "XMLBlob":
			withStatus(0, func(s int) models.Response { return mediaResponse(s, mediaXML, models.Schema{}) })
		case "String":
			withStatus(0, func(s int) models.Response { return mediaResponse(s, mediaText, models.Schema{Type: "string"}) })
		case "HTML", "HTMLBlob", "Render":
			withStatus(0, func(s int) models.Response { return mediaResponse(s, mediaHTML, models.Schema{Type: "string"}) })
		case "Blob", "Stream":
			withStatus(0, func(s int) models.Response { m := mediaArg(1); return mediaResponse(s, m, mediaSchema(m)) })
		case "File", "Attachment", "Inline":
			put(200, mediaResponse(200, mediaBinary, binarySchema))
		case "NoContent", "Redirect":
			withStatus(0, statusOnly)
		}
	case styleFiber:
		status := 200
		if !onCtx {
			// c.Status(201).JSON(v)
			inner, ok := sel.X.(*ast.CallExpr)
			if !ok {
				return
			}
			innerSel, ok := inner.Fun.(*ast.SelectorExpr)
			if !ok || innerSel.Sel.Name != "Status" || !isIdentNamed(innerSel.X, rc.hp.ctx) || len(inner.Args) < 1 {
				return
			}
			s, ok := a.statusOf(rc, inner.Args[0])
			if !ok {
				return
			}
			status = s
		}
		switch method {
		case "JSON":
			if len(args) >= 1 {
				put(status, jsonResponse(status, body(0)))
			}
		case "XML":
			if len(args) >= 1 {
				put(status, mediaResponse(status, mediaXML, body(0)))
			}
		case "SendString": // fiber keeps a Content-Type set earlier (c.Set / c.Type), else text/plain
			m := rc.contentTypeAt(call.Pos())
			if m == "" {
				m = mediaText
			}
			put(status, mediaResponse(status, m, mediaSchema(m)))
		case "Render":
			put(status, mediaResponse(status, mediaHTML, models.Schema{Type: "string"}))
		case "SendFile", "Download", "SendStream":
			put(status, mediaResponse(status, mediaBinary, binarySchema))
		case "Send":
			if m := rc.contentTypeAt(call.Pos()); m != "" {
				put(status, mediaResponse(status, m, mediaSchema(m)))
			} else {
				put(status, statusOnly(status))
			}
		case "SendStatus":
			withStatus(0, statusOnly)
		case "Redirect": // c.Redirect(location[, status]); fiber defaults to 302
			s := 302
			if len(args) >= 2 {
				if v, ok := a.statusOf(rc, args[1]); ok {
					s = v
				}
			}
			put(s, statusOnly(s))
		}
	}
}

func (a *Analyzer) statusOf(rc *responseCtx, e ast.Expr) (int, bool) {
	b := rc.arg(e)
	return a.statusFromExpr(b.scope, b.expr)
}

// netHTTPResponses tracks WriteHeader/render.Status per block, then records writes at that status.
func (a *Analyzer) netHTTPResponses(rc *responseCtx, responses map[int]models.Response) {
	w := rc.hp.writer
	ast.Inspect(rc.hf.body, func(n ast.Node) bool {
		if _, isLit := n.(*ast.FuncLit); isLit {
			return false
		}
		block, ok := n.(*ast.BlockStmt)
		if !ok {
			return true
		}
		status := 200
		explicit := false
		for _, stmt := range block.List {
			var call *ast.CallExpr
			switch s := stmt.(type) {
			case *ast.ExprStmt:
				call, _ = s.X.(*ast.CallExpr)
			case *ast.ReturnStmt:
				if len(s.Results) == 1 {
					call, _ = s.Results[0].(*ast.CallExpr)
				}
			case *ast.AssignStmt: // _, _ = w.Write(b)
				if len(s.Rhs) == 1 {
					call, _ = s.Rhs[0].(*ast.CallExpr)
				}
			case *ast.IfStmt: // if err := json.NewEncoder(w).Encode(v); err != nil
				if as, ok := s.Init.(*ast.AssignStmt); ok && len(as.Rhs) == 1 {
					call, _ = as.Rhs[0].(*ast.CallExpr)
				}
			}
			if call == nil {
				continue
			}
			put := func(s int, r models.Response) { rc.record(responses, call, s, r) }
			// written reports a raw write: typed by the Content-Type set before it, else fallback.
			written := func(fallback string) {
				m := rc.contentTypeAt(call.Pos())
				if m == "" {
					m = fallback
				}
				if m == "" {
					put(status, statusOnly(status))
					return
				}
				put(status, mediaResponse(status, m, mediaSchema(m)))
			}
			sel, _ := call.Fun.(*ast.SelectorExpr)
			name := calleeBaseName(call.Fun)
			pkg := ""
			if sel != nil {
				if q, ok := sel.X.(*ast.Ident); ok {
					pkg = rc.hf.file.imports[q.Name]
				}
			}
			isRender := strings.HasPrefix(pkg, "github.com/go-chi/render")
			writerArg := func(i int) bool { return len(call.Args) > i && isIdentNamed(call.Args[i], w) }
			switch {
			case name == "WriteHeader" && sel != nil && isIdentNamed(sel.X, w) && len(call.Args) == 1:
				if s, ok := a.statusOf(rc, call.Args[0]); ok {
					status, explicit = s, true
					put(s, statusOnly(s))
				}
			case isRender && name == "Status" && len(call.Args) == 2:
				if s, ok := a.statusOf(rc, call.Args[1]); ok {
					status, explicit = s, true
				}
			case name == "Encode" && isEncoderFor(call, w) && len(call.Args) == 1:
				media := mediaJSON
				if encoderPkg(call) == "xml" {
					media = mediaXML
				}
				put(status, mediaResponse(status, media, a.bodySchema(rc.arg(call.Args[0]))))
			case pkg == "net/http" && name == "Error" && len(call.Args) == 3:
				if s, ok := a.statusOf(rc, call.Args[2]); ok {
					put(s, mediaResponse(s, mediaText, models.Schema{Type: "string"}))
				}
			case pkg == "net/http" && name == "Redirect" && len(call.Args) == 4:
				if s, ok := a.statusOf(rc, call.Args[3]); ok {
					put(s, statusOnly(s))
				}
			case pkg == "net/http" && (name == "ServeFile" || name == "ServeContent" || name == "ServeFileFS") && writerArg(0):
				written(mediaBinary)
			case (pkg == "fmt" && strings.HasPrefix(name, "Fprint") || pkg == "io" && name == "WriteString") && writerArg(0):
				written(mediaText)
			case isRender && (name == "JSON" || name == "Respond" || name == "DefaultResponder") && len(call.Args) == 3:
				if isNoBody(rc.hf.file, call.Args[2]) {
					put(status, statusOnly(status))
				} else {
					put(status, jsonResponse(status, a.bodySchema(rc.arg(call.Args[2]))))
				}
			case isRender && name == "XML" && len(call.Args) == 3:
				put(status, mediaResponse(status, mediaXML, a.bodySchema(rc.arg(call.Args[2]))))
			case isRender && name == "PlainText" && len(call.Args) == 3:
				put(status, mediaResponse(status, mediaText, models.Schema{Type: "string"}))
			case isRender && name == "HTML" && len(call.Args) == 3:
				put(status, mediaResponse(status, mediaHTML, models.Schema{Type: "string"}))
			case isRender && name == "Data" && len(call.Args) == 3:
				put(status, mediaResponse(status, mediaBinary, binarySchema))
			case isRender && name == "NoContent":
				put(204, statusOnly(204))
			case isRender && name == "Render" && len(call.Args) == 3:
				b := rc.arg(call.Args[2])
				s := status
				if !explicit {
					if code, ok := a.renderStatus(b); ok {
						s = code
					}
				}
				put(s, jsonResponse(s, a.bodySchema(b)))
			case isRender && name == "RenderList" && len(call.Args) == 3:
				put(status, jsonResponse(status, models.Schema{Type: "array", Items: &models.Schema{}}))
			case name == "Write" && sel != nil && isIdentNamed(sel.X, w):
				written("")
			}
		}
		return true
	})
}

// encoderPkg returns the package of a NewEncoder(w).Encode receiver ("json", "xml", ...).
func encoderPkg(call *ast.CallExpr) string {
	sel, ok := call.Fun.(*ast.SelectorExpr)
	if !ok {
		return ""
	}
	inner, ok := sel.X.(*ast.CallExpr)
	if !ok {
		return ""
	}
	if s, ok := inner.Fun.(*ast.SelectorExpr); ok {
		if q, ok := s.X.(*ast.Ident); ok {
			return q.Name
		}
	}
	return ""
}

// isIdentNamed matches an identifier, or a recv.Field selector when name is
// dotted (a context held in a struct field; see receiverContext).
func isIdentNamed(e ast.Expr, name string) bool {
	if name == "" {
		return false
	}
	if recv, field, ok := strings.Cut(name, "."); ok {
		sel, ok := e.(*ast.SelectorExpr)
		return ok && sel.Sel.Name == field && isIdentNamed(sel.X, recv)
	}
	id, ok := e.(*ast.Ident)
	return ok && id.Name == name
}

// isEncoderFor matches json.NewEncoder(w).Encode(v).
func isEncoderFor(call *ast.CallExpr, w string) bool {
	sel, ok := call.Fun.(*ast.SelectorExpr)
	if !ok {
		return false
	}
	inner, ok := sel.X.(*ast.CallExpr)
	if !ok || calleeBaseName(inner.Fun) != "NewEncoder" || len(inner.Args) != 1 {
		return false
	}
	return isIdentNamed(inner.Args[0], w)
}

// renderStatus finds the HTTPStatusCode a go-chi/render Renderer sets in its composite literal
// (the convention of render's ErrResponse), e.g. ErrNotFound = &ErrResponse{HTTPStatusCode: 404}.
func (a *Analyzer) renderStatus(b bound) (int, bool) {
	lit := a.compositeFor(b, 0)
	if lit == nil {
		return 0, false
	}
	for _, elt := range lit.Elts {
		kv, ok := elt.(*ast.KeyValueExpr)
		if !ok {
			continue
		}
		if k, ok := kv.Key.(*ast.Ident); ok && k.Name == "HTTPStatusCode" {
			return resolveStatusCode(kv.Value)
		}
	}
	return 0, false
}

// compositeFor finds the composite literal an expression evaluates to (directly, through a
// package variable, or as the single returned literal of a project function).
func (a *Analyzer) compositeFor(b bound, depth int) *ast.CompositeLit {
	if depth > 3 || b.expr == nil {
		return nil
	}
	switch e := b.expr.(type) {
	case *ast.CompositeLit:
		return e
	case *ast.UnaryExpr:
		if e.Op == token.AND {
			return a.compositeFor(bound{e.X, b.scope}, depth+1)
		}
	case *ast.Ident, *ast.SelectorExpr:
		if id, ok := e.(*ast.Ident); ok {
			if v, ok := b.scope.values[id.Name]; ok {
				return a.compositeFor(bound{v, b.scope}, depth+1)
			}
		}
		if vi := a.proj.lookupValue(b.scope.file, e); vi != nil && vi.index < len(vi.spec.Values) {
			s := &funcScope{p: a.proj, file: vi.file, vars: map[string]tref{}, values: map[string]ast.Expr{}}
			return a.compositeFor(bound{vi.spec.Values[vi.index], s}, depth+1)
		}
	case *ast.CallExpr:
		targets := b.scope.resolveCallee(e.Fun)
		if len(targets) != 1 || targets[0].decl.Body == nil {
			return nil
		}
		g := targets[0]
		gs := a.proj.newFuncScope(g.file, g, g.decl.Type, g.decl.Body)
		for _, stmt := range g.decl.Body.List {
			if ret, ok := stmt.(*ast.ReturnStmt); ok && len(ret.Results) == 1 {
				return a.compositeFor(bound{ret.Results[0], gs}, depth+1)
			}
		}
	}
	return nil
}

// signatureResponseType supports typed handler signatures returning (Resp, error).
func (a *Analyzer) signatureResponseType(hf *handlerFunc, hp handlerParams) tref {
	if hp.style == styleUnknown || hp.style == styleNetHTTP || hf.ftype.Results == nil || len(hf.ftype.Results.List) < 2 {
		return tref{}
	}
	t := tref{hf.ftype.Results.List[0].Type, hf.file}
	if a.isProjectStructish(t) {
		return t
	}
	return tref{}
}

// bodySchema infers the JSON schema of a response body expression.
func (a *Analyzer) bodySchema(b bound) models.Schema {
	return a.exprSchema(b.scope, b.expr, 0)
}

var ctxStringReads = map[string]bool{
	"Param": true, "Params": true, "Query": true, "DefaultQuery": true, "QueryParam": true,
	"FormValue": true, "PostForm": true, "GetHeader": true, "FullPath": true, "ClientIP": true,
}

// exprSchema infers the schema of the JSON a value marshals to. Unknown shapes are left untyped
// (an empty schema means "any JSON") rather than guessed.
func (a *Analyzer) exprSchema(scope *funcScope, expr ast.Expr, depth int) models.Schema {
	if depth > 6 || expr == nil {
		return models.Schema{}
	}
	switch e := expr.(type) {
	case *ast.ParenExpr:
		return a.exprSchema(scope, e.X, depth+1)
	case *ast.UnaryExpr:
		if e.Op == token.AND {
			return a.exprSchema(scope, e.X, depth+1)
		}
	case *ast.CompositeLit:
		if e.Type == nil {
			return models.Schema{}
		}
		if a.isMapLiteralType(scope, e.Type) {
			return a.mapLiteralSchema(scope, e, depth)
		}
		if at, ok := e.Type.(*ast.ArrayType); ok {
			item := a.typeSchema(scope.file, at.Elt)
			if len(e.Elts) > 0 {
				if s := a.exprSchema(scope, e.Elts[0], depth+1); !isEmptySchema(s) {
					item = s
				}
			}
			return models.Schema{Type: "array", Items: &item}
		}
		return a.typeSchema(scope.file, e.Type)
	case *ast.Ident:
		if e.Name == "nil" {
			return models.Schema{Nullable: true}
		}
		// A map literal built up in a variable keeps its keys: resp := gin.H{...}; resp["x"] = y
		if v, ok := scope.values[e.Name]; ok {
			if lit, isLit := v.(*ast.CompositeLit); isLit && lit.Type != nil && a.isMapLiteralType(scope, lit.Type) {
				return a.mapLiteralSchema(scope, lit, depth)
			}
		}
	case *ast.CallExpr:
		if sel, ok := e.Fun.(*ast.SelectorExpr); ok && ctxStringReads[sel.Sel.Name] {
			if t := scope.typeOf(sel.X); t.ok() {
				if pkg, typ := qualifiedTypeParts(t.expr); (typ == "Context" || typ == "Ctx") && t.file.imports[pkg] != "" {
					return models.Schema{Type: "string"}
				}
			}
		}
	}
	if t := scope.typeOf(expr); t.ok() {
		return a.typeSchema(t.file, t.expr)
	}
	return models.Schema{}
}

// isMapLiteralType reports map types, including gin.H / echo.Map / fiber.Map and project map types.
func (a *Analyzer) isMapLiteralType(scope *funcScope, t ast.Expr) bool {
	switch e := t.(type) {
	case *ast.MapType:
		return true
	case *ast.SelectorExpr:
		if e.Sel.Name == "H" || e.Sel.Name == "Map" {
			return true
		}
	}
	if ti := a.proj.lookupType(scope.file, t); ti != nil {
		_, isMap := ti.spec.Type.(*ast.MapType)
		return isMap
	}
	return false
}

func (a *Analyzer) mapLiteralSchema(scope *funcScope, lit *ast.CompositeLit, depth int) models.Schema {
	props := make(map[string]models.Schema)
	for _, elt := range lit.Elts {
		kv, ok := elt.(*ast.KeyValueExpr)
		if !ok {
			continue
		}
		key, ok := a.proj.stringValue(scope.file, kv.Key, 0)
		if !ok {
			continue
		}
		props[key] = a.exprSchema(scope, kv.Value, depth+1)
	}
	return models.Schema{Type: "object", Properties: props}
}

// isNoBody matches http.NoBody, which handlers pass to say "no response body".
func isNoBody(f *goFile, e ast.Expr) bool {
	sel, ok := e.(*ast.SelectorExpr)
	if !ok || sel.Sel.Name != "NoBody" {
		return false
	}
	q, ok := sel.X.(*ast.Ident)
	return ok && f.imports[q.Name] == "net/http"
}
