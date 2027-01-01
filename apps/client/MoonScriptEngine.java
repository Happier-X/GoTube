package dev.mygo;

import java.net.URI;
import java.nio.ByteBuffer;
import java.nio.charset.StandardCharsets;
import java.util.regex.Matcher;
import java.util.regex.Pattern;
import org.json.JSONArray;
import org.json.JSONObject;
import org.jsoup.Jsoup;
import org.jsoup.nodes.Element;
import org.jsoup.select.Elements;
import org.mozilla.javascript.BaseFunction;
import org.mozilla.javascript.Context;
import org.mozilla.javascript.ContextFactory;
import org.mozilla.javascript.ScriptRuntime;
import org.mozilla.javascript.Scriptable;
import org.mozilla.javascript.ScriptableObject;

/** Runs a single pinned rule in the isolated service. No shared state between calls. */
final class MoonScriptEngine {
    static final int LIMIT = 1 << 20;
    interface Fetch { String get(String url) throws Exception; }
    static final class Timeout extends Error {}

    private static final class Budget extends ContextFactory {
        final long start = System.nanoTime();
        int remaining = 5_000_000;

        @Override protected void observeInstructionCount(Context cx, int count) {
            remaining -= count;
            if (remaining < 0 || System.nanoTime() - start > 4_800_000_000L) throw new Timeout();
        }
    }

    private static String url(String base, String path) {
        URI uri = URI.create(base).resolve(path);
        if (!"https".equals(uri.getScheme()) || uri.getHost() == null ||
                uri.getUserInfo() != null || uri.getPort() != -1) throw new IllegalArgumentException();
        return uri.toASCIIString();
    }

    private static String css(String query) {
        if (query.length() > 512) throw new IllegalArgumentException();
        return query.replace("&&", " ").trim();
    }

    private static final Pattern INDEX = Pattern.compile(":eq\\((-?\\d{1,9})\\)$");

    // DRPY indexes the matching set, while jsoup's :eq(n) indexes siblings.
    // Resolve indexed groups before descending into the next selector.
    private static Elements select(Element root, String query) {
        if (query.length() > 512) throw new IllegalArgumentException();
        if (!query.contains(":eq(")) return root.select(css(query));
        String[] parts = query.split("&&");
        Elements matches = new Elements();
        for (String part : parts) {
            String selector = part.trim();
            Matcher index = INDEX.matcher(selector);
            if (index.find()) {
                matches = root.select(selector.substring(0, index.start()));
                int offset = Integer.parseInt(index.group(1));
                if (offset < 0) offset += matches.size();
                if (offset < 0 || offset >= matches.size()) return new Elements();
                matches = new Elements(matches.get(offset));
            } else {
                matches = root.select(selector);
            }
            if (matches.isEmpty()) break;
            root = matches.first();
        }
        return matches;
    }

    private static String field(Element root, String query) {
        if (root == null || query.isEmpty() || query.length() > 512) return "";
        String[] options = query.split("\\|\\|", 9);
        for (int i = 0; i < Math.min(8, options.length); i++) {
            String key = options[i].trim();
            if (key.isEmpty() || key.equals("*")) continue;
            String value = fieldValue(root, key).trim();
            if (!value.isEmpty()) return value;
        }
        return "";
    }

    private static String fieldValue(Element root, String query) {
        int cut = query.lastIndexOf("&&");
        String attr = query.substring(cut < 0 ? 0 : cut + 2).trim();
        String selector = cut < 0 ? "" : query.substring(0, cut);
        Element item;
        if (selector.isEmpty()) {
            item = root instanceof org.jsoup.nodes.Document doc ? doc.body().children().first() : root;
        } else {
            item = selector.contains(":eq(") ? select(root, selector).first() : root.selectFirst(css(selector));
        }
        if (item == null) return "";
        if ("Text".equalsIgnoreCase(attr)) return item.text();
        if ("Html".equalsIgnoreCase(attr)) return item.html();
        return item.attr(attr);
    }

    private static String elements(Element doc, String query) {
        JSONArray list = new JSONArray();
        int size = 0;
        for (Element item : select(doc, query)) {
            String s = item.outerHtml();
            size += s.length();
            if (size > LIMIT) throw new IllegalArgumentException();
            list.put(s);
            if (list.length() >= 100) break;
        }
        return list.toString();
    }

    // Keep each match attached to its document. Parsing a detached <tr>
    // again as a standalone page loses its cells and positional selectors.
    private static String searchRows(Element doc, String key) throws Exception {
        if (key.length() > 16384) throw new IllegalArgumentException();
        JSONArray fields = new JSONArray(key);
        JSONArray rows = new JSONArray();
        int size = 0;
        String group = fields.optString(5, ""), item = css(fields.getString(0));
        int sections = 0;
        // A double recommendation selects cards inside each matching section.
        // Keep one result count and size budget for the entire page.
        for (Element section : group.isEmpty() ? java.util.Collections.singletonList(doc) : doc.select(css(group))) {
            if (++sections > 100) break;
            for (Element node : section.select(item)) {
                JSONArray row = new JSONArray();
                for (int i = 1; i <= 4; i++) {
                    String selector = fields.optString(i, "").trim();
                    String value = selector.isEmpty() ? "" : field(node, selector);
                    size += value.length();
                    if (size > LIMIT) throw new IllegalArgumentException();
                    row.put(value);
                }
                rows.put(row);
                if (rows.length() >= 100) return rows.toString();
            }
        }
        return rows.toString();
    }

    // Read both fields directly from the selected nodes. The 100-result search
    // limit must not truncate a series or force a reparse of each link.
    private static String episodes(Element doc, String key) throws Exception {
        if (key.length() > 16384) throw new IllegalArgumentException();
        JSONArray args = new JSONArray(key);
        String page = args.getString(0), text = args.getString(2), link = args.getString(3);
        StringBuilder out = new StringBuilder();
        int count = 0;
        for (Element node : select(doc, args.getString(1))) {
            String href = field(node, link).trim();
            if (href.isEmpty() || href.length() > 8192) continue;
            try { href = url(page, href); }
            catch (IllegalArgumentException invalid) { continue; }
            if (href.length() > 8192 || href.contains("#") || href.contains("$$$")) continue;
            String label = field(node, text).replace("$","").replace("#","").trim();
            if (out.length() > 0) out.append('#');
            out.append(label).append('$').append(href);
            if (out.length() > 192 * 1024) throw new IllegalArgumentException();
            if (++count == 1000) break;
        }
        return out.toString();
    }

    // Only strings cross this boundary. All network requests still go through
    // the parent process's exact host list, DNS validation and request budget.
    private static BaseFunction bridge(Scriptable scope, Fetch fetch) {
        return new BaseFunction(scope, ScriptableObject.getFunctionPrototype(scope)) {
            // The bridge is private to this invocation. Keep the page separate
            // from the most recent result fragment so tabs don't evict the page.
            private String page, fragment;
            private org.jsoup.nodes.Document document, row;
            private org.jsoup.nodes.Document parse(String html, boolean full) {
                if (html.length() > LIMIT) throw new IllegalArgumentException();
                if (html.equals(page)) return document;
                org.jsoup.nodes.Document parsed = html.equals(fragment) ? row : Jsoup.parse(html);
                if (full) { page = html; document = parsed; }
                else { fragment = html; row = parsed; }
                return parsed;
            }
            @Override public Object call(Context cx, Scriptable global, Scriptable self, Object[] args) {
                if (args.length != 3) throw ScriptRuntime.typeError("arguments");
                String op = Context.toString(args[0]);
                String raw = Context.toString(args[1]);
                String key = Context.toString(args[2]);
                try {
                    switch (op) {
                        case "get": return fetch.get(url("", raw));
                        case "join": return url(raw, key);
                        case "one": return field(parse(raw, false), key);
                        case "all": return elements(parse(raw, true), key);
                        case "searchRows": return searchRows(parse(raw, true), key);
                        case "episodes": return episodes(parse(raw, true), key);
                        default: throw new IllegalArgumentException();
                    }
                } catch (Exception failure) { throw ScriptRuntime.typeError("rule operation failed"); }
            }
        };
    }

    static String run(byte[] bytes, JSONObject args, Fetch fetch) throws Exception {
        JSONObject plugin = args.getJSONObject("plugin");
        String engine = plugin.getString("engine");
        if (bytes.length > LIMIT || !("drpy".equals(engine) || "js".equals(engine)))
            throw new IllegalArgumentException();
        String source = StandardCharsets.UTF_8.newDecoder().decode(ByteBuffer.wrap(bytes)).toString()
            .replaceFirst("^\uFEFF", "")
            // Only this built-in binding is available. Never load external modules.
            .replaceAll("(?m)^[ \\t]*import\\s*\\{\\s*net\\s*\\}\\s*from\\s*(['\"])catvod\\1[ \\t]*;?", "")
            .replaceFirst("(?m)^\\s*export\\s+default\\s+", "module.exports = ")
            .replaceAll("(?m)^\\s*export\\s+(?=(?:function|const|let|var)\\s+)", "");
        String flag = args.optString("flag", "");
        if ("search".equals(args.getString("op")) && !flag.matches("[1-9][0-9]*")) flag = "1";
        JSONObject input = new JSONObject().put("op", args.getString("op"))
            .put("value", args.getString("value")).put("flag", flag)
            .put("ext", plugin.optString("ext", "")).put("siteKey", plugin.optString("siteKey", ""));
        try (Context cx = new Budget().enterContext()) {
            cx.setLanguageVersion(Context.VERSION_ES6);
            cx.setInterpretedMode(true);
            cx.setMaximumInterpreterStackDepth(128);
            cx.setInstructionObserverThreshold(10000);
            cx.setClassShutter(name -> false);
            ScriptableObject scope = cx.initSafeStandardObjects();
            int attrs = ScriptableObject.READONLY | ScriptableObject.PERMANENT | ScriptableObject.DONTENUM;
            scope.defineProperty("__bridge", bridge(scope, fetch), attrs);
            scope.defineProperty("__params", input.toString(), attrs);
            cx.evaluateString(scope, HELPERS, "helpers", 1, null);
            Object result = cx.evaluateString(scope, source + "\n;__dispatch(JSON.parse(__params));", "rule", 1, null);
            if (result instanceof Scriptable) {
                // Drain only jobs queued by this invocation. No timers or external event loop.
                cx.processMicrotasks();
                result = ScriptableObject.getProperty((Scriptable) result, "json");
            }
            if (!(result instanceof CharSequence) || ((CharSequence)result).length() > 192 * 1024)
                throw new IllegalArgumentException();
            return result.toString();
        }
    }

    // A deliberately small TVBox interface. The subscription's
    // interpreter, imports and request headers are never loaded or forwarded.
    private static final String HELPERS = """
        var module = {exports:{}}, exports = module.exports;
        var IOS_UA = '', MOBILE_UA = '', PC_UA = '', fetch_params = {headers:{}};
        function fetch(raw, opts) {
            if (opts && ((opts.method && String(opts.method).toUpperCase() !== 'GET') || opts.body))
                throw Error('GET only');
            return __bridge('get',raw,'');
        }
        var request = fetch;
        function req(raw, opts) { return {content:fetch(raw,opts),code:200,headers:{}}; }
        // MyDouyin jsHost / catvod API, using only the existing broker's text GET.
        function http(raw, opts) {
            return Promise.resolve().then(function(){
                if (opts && (opts.data != null || opts.body != null || Number(opts.buffer) === 2))
                    throw Error('text GET only');
                return req(String(raw),opts);
            });
        }
        var net = {http:http,req:http};
        function urljoin(base,path) { return path ? __bridge('join',base,path) : ''; }
        function pdfa(html,css) { return JSON.parse(__bridge('all',html,css)); }
        function pdfh(html,css) { return css ? __bridge('one',html,css) : ''; }
        function pd(html,css,base) { return urljoin(base || rule.host,pdfh(html,css)); }
        var jsp = {pdfa:pdfa,pdfh:pdfh,pd:pd};
        function __search(r,word,path,selector,page,grouped) {
            if (path === undefined) path = r.searchUrl.split('**').join(encodeURIComponent(word)).split('fypage').join(page || '1');
            var base = urljoin(r.host,path), html = fetch(base);
            var baseFields = String(r.一级 || '').split(';');
            var fields = (selector || r.搜索 || '*').split(';').map(function(f){return f.trim();});
            var group = grouped && fields.length >= 6 ? fields.shift() : '';
            if (fields.length === 1 && fields[0] === '*') fields = baseFields;
            else fields = fields.map(function(f,i){return f === '*' ? baseFields[i] || '' : f;});
            var json = fields[0].indexOf('json:') === 0;
            function read(obj,path) {
                if (!path) return '';
                if (path === '$') return obj;
                var keys = path.replace(/^\\$\\.?/,'').replace(/\\[(\\d+)\\]/g,'.$1').split('.');
                return keys.reduce(function(v,k){
                    return v != null && Object.prototype.hasOwnProperty.call(v,k) ? v[k] : '';
                },obj);
            }
            var items = json ? read(JSON.parse(html),fields[0].slice(5).replace(/\\[\\*\\]$/,'')) :
                JSON.parse(__bridge('searchRows',html,JSON.stringify(fields.slice(0,5).concat(group))));
            if (!Array.isArray(items)) return {list:[]};
            var list = [];
            items.slice(0,100).forEach(function(row) {
                function field(i) { return json ? read(row,fields[i]) : row[i-1]; }
                var title = field(1), link = field(4);
                if (typeof title !== 'string' || !title.trim() ||
                    (typeof link !== 'string' && typeof link !== 'number')) return;
                title = title.trim();
                var path = String(link).trim();
                if (!path) return;
                if (r.detailUrl && !/^(https:|\\/)/.test(path)) path = r.detailUrl.split('fyid').join(path);
                var page, pic = '';
                try { page = urljoin(base,path); } catch (invalid) { return; }
                try { pic = urljoin(base,field(2)); } catch (ignored) {}
                var hit = {vod_id:JSON.stringify([page,title,pic]),vod_name:title,vod_pic:pic,
                           vod_remarks:String(field(3) || '')};
                if (json) {
                    var year = read(row,'vod_year') || read(row,'year');
                    var douban = read(row,'vod_douban_id') || read(row,'douban_id');
                    if ((typeof year === 'string' || typeof year === 'number') && /^[0-9]{4}$/.test(year))
                        hit.vod_year = String(year);
                    if ((typeof douban === 'string' || typeof douban === 'number') && /^[1-9][0-9]{0,14}$/.test(douban))
                        hit.vod_douban_id = String(douban);
                }
                list.push(hit);
            });
            return {list:list};
        }
        function __exclude(pattern) {
            if (!pattern) return null;
            try { return new RegExp(pattern); } catch (invalid) { return null; }
        }
        function __detail(r,id) {
            var data = JSON.parse(id), page = data[0], spec = r.二级;
            var row = {vod_id:id,vod_name:data[1],vod_pic:data[2],vod_play_from:r.title || '默认'};
            if (spec === '*') row.vod_play_url = '正片$' + page;
            else {
                var html = fetch(page);
                var title = String(spec.title || '').split(';');
                row.vod_name = pdfh(html,title[0]).trim() || row.vod_name;
                var type = pdfh(html,title[1]).trim();
                if (type) row.type_name = type;
                var desc = String(spec.desc || '').split(';');
                ['remarks','year','area','actor','director'].forEach(function(key,i){
                    var value = pdfh(html,desc[i]);
                    if (value) row['vod_'+key] = value;
                });
                var pic = pdfh(html,spec.img).trim();
                if (pic) {
                    try { row.vod_pic = urljoin(page,pic); } catch (invalid) {}
                }
                row.vod_content = pdfh(html,spec.content);
                var tabs = spec.tabs && spec.lists.indexOf('#id') >= 0 ? pdfa(html,spec.tabs) : [];
                function option(k) { return spec[k] == null ? r[k] : spec[k]; }
                var exclude = __exclude(option('tab_exclude'));
                var remove = option('tab_remove'), order = option('tab_order'), rename = option('tab_rename');
                if (!Array.isArray(order)) order = [];
                var lines = [];
                for (var i=0; i<Math.min(16,tabs.length || 1); i++) {
                    var name = tabs[i] ? pdfh(tabs[i],spec.tab_text || 'Text') : row.vod_play_from;
                    name = name.trim() || ('线路' + (i+1));
                    if ((exclude && name.match(exclude)) || (Array.isArray(remove) && remove.indexOf(name) >= 0)) continue;
                    // Select by the original tab index before sorting or renaming.
                    if (spec.lists.indexOf('#idv') >= 0 && !/^[A-Za-z0-9_\\u3400-\\u9fff-]{1,64}$/.test(name)) continue;
                    var selector = spec.lists.split('#idv').join(name).split('#id').join(String(i));
                    var episodes = __bridge('episodes',html,JSON.stringify([page,
                        selector,spec.list_text || 'Text',spec.list_url || 'href']));
                    if (!episodes.length) continue;
                    var rank = order.indexOf(name), alias = rename && rename[name];
                    if (typeof alias === 'string' && alias) name = alias;
                    name = name.replace(/[$#]/g,'').trim() || ('线路' + (i+1));
                    lines.push({index:i,rank:rank < 0 ? order.length : rank,name:name,episodes:episodes});
                }
                lines.sort(function(a,b){return a.rank-b.rank || a.index-b.index;});
                row.vod_play_from = lines.map(function(line){return line.name;}).join('$$$');
                row.vod_play_url = lines.map(function(line){return line.episodes;}).join('$$$');
            }
            return {list:[row]};
        }
        function __lazy(r,input,flag) {
            if (r.lazy) {
                if (typeof r.lazy === 'function') return r.lazy.call(r,input,flag);
                if (typeof r.lazy !== 'string' || r.lazy.indexOf('js:') !== 0) throw Error('lazy');
                eval(r.lazy.slice(3));
            } else if (r.play_parse) throw Error('missing lazy');
            return input;
        }
        // Adapted from MyDouyin internal/tvbox/js_spider.go (Apache-2.0,
        // third_party/mydouyin/LICENSE) for the isolated Rhino runtime.
        function __after(value, fn) {
            return value && typeof value.then === 'function' ? value.then(fn) : fn(value);
        }
        function __invoke(api,p) {
            if (!api) throw Error('missing spider');
            var init = typeof api.init === 'function' ? api.init(p.ext,p.siteKey) : null;
            return __after(init,function(){
                var v = p.value;
                if (p.op === 'home') return (api.home || api.homeContent).call(api,true);
                if (p.op === 'homeVod') return (api.homeVod || api.homeVideoContent).call(api);
                if (p.op === 'action') return api.action(v);
                if (p.op === 'category') {
                    var parts = p.flag.split('\\n');
                    return (api.category || api.categoryContent).call(api,v,Number(parts[0]),true,JSON.parse(parts[1]));
                }
                if (p.op === 'search') return typeof api.search === 'function' ?
                    api.search(v,false,Number(p.flag) || 1) : api.searchContent(v,false,p.flag || '1');
                if (p.op === 'detail') return typeof api.detail === 'function' ?
                    api.detail(v) : api.detailContent([v]);
                if (p.op === 'play') return (typeof api.play === 'function' ?
                    api.play : api.playerContent).call(api,p.flag,v,[]);
                throw Error('unknown operation');
            });
        }
        function __dispatch(p) {
            var value = p.value, result;
            if (typeof rule !== 'undefined' && (rule.searchUrl || rule.url || rule.class_parse || rule.推荐)) {
                if (p.op === 'home') {
                    var names = String(rule.class_name || '').split('&');
                    var ids = String(rule.class_url || '').split('&');
                    var cats = [], exclude = __exclude(rule.class_exclude);
                    names.slice(0,100).forEach(function(name,i){
                        if (name && ids[i] && !(exclude && name.match(exclude)))
                            cats.push({type_id:ids[i],type_name:name});
                    });
                    if (rule.class_parse) {
                        var parts = rule.class_parse.split(';');
                        var doc = fetch(urljoin(rule.host,rule.homeUrl || '/'));
                        var rows = JSON.parse(__bridge('searchRows',doc,JSON.stringify(parts.slice(0,3))));
                        rows.forEach(function(row){
                            var match = parts[3] ? row[1].match(parts[3]) : [row[1],row[1]];
                            if (row[0] && !(exclude && row[0].match(exclude)) &&
                                match && match[1] && cats.length < 100 &&
                                !cats.some(function(c){return c.type_id === match[1];}))
                                cats.push({type_id:match[1],type_name:row[0]});
                        });
                    }
                    result = {'class':cats,filters:rule.filter || {},list:[]};
                }
                if (p.op === 'homeVod' && rule.推荐) {
                    result = __search(rule,'',rule.homeUrl || '/',rule.推荐,1,rule.double && rule.推荐 !== '*');
                }
                if (p.op === 'category') {
                    var pg = p.flag.split('\\n');
                    var filter = JSON.parse(pg[1]) || {}, path = rule.url;
                    var defaults = (rule.filter_def && rule.filter_def[value]) || {};
                    var first = path.match(/\\[([^\\[\\]]+)\\]$/);
                    if (first) path = pg[0] === '1' ? first[1] : path.slice(0,first.index);
                    path = path.split('fypage').join(pg[0]).split('fyfilter').join(rule.filter_url || '')
                        .replace(/\\{\\{\\s*fl\\.(\\w+)(?:\\s+or\\s+['"]([^'"]*)['"])?\\s*\\}\\}/g,
                            function(_,k,fallback){
                                var v = Object.prototype.hasOwnProperty.call(filter,k) ? filter[k] :
                                    Object.prototype.hasOwnProperty.call(defaults,k) ? defaults[k] : '';
                                return encodeURIComponent(v || fallback || '');
                            })
                        .split('fyclass').join(encodeURIComponent(value));
                    result = __search(rule,'',path,rule.一级);
                }
                if (p.op === 'search') result = __search(rule,value,undefined,undefined,p.flag);
                if (p.op === 'detail') result = __detail(rule,value);
                if (p.op === 'play') result = __lazy(rule,value,p.flag);
            } else {
                var api = typeof __jsEvalReturn === 'function' ? __jsEvalReturn() : module.exports;
                if (typeof api === 'function') {
                    api = api();
                } else if (api && !api.search && !api.searchContent && !api.detail && !api.detailContent &&
                    !api.home && !api.homeContent && !api.category && !api.categoryContent &&
                    !api.play && !api.playerContent && !api.action && !api.then) api = this;
                result = __after(api,function(obj){return __invoke(obj,p);});
            }
            if (result && typeof result.then === 'function') {
                var box = {};
                result.then(function(out){box.json=__encode(p,out);});
                return box;
            }
            return __encode(p,result);
        }
        function __encode(p,result) {
            if (p.op === 'action') return typeof result === 'string' ? result : JSON.stringify(result);
            if (typeof result === 'string') {
                result = result.trim();
                if (p.op === 'play' && result.indexOf('https://') === 0) result = {parse:0,url:result};
                else result = JSON.parse(result);
            }
            if (p.op !== 'play' && result && !result.list && result.data &&
                (Array.isArray(result.data) || Array.isArray(result.data.list) ||
                 (p.op === 'detail' && result.data.vod_id != null && result.data.vod_play_url)))
                result = result.data;
            if (p.op === 'detail' && result && result.vod_id != null && result.vod_play_url && !result.list)
                result = {list:[result]};
            if (p.op === 'play' && result) {
                // Keep both layers for the host, which combines parser requirements
                // and filters playback headers. Never replace a top-level URL.
                var nestedPlay = !('url' in Object(result)) && result.data && result.data.url;
                if (nestedPlay) {
                    if (result.data.parse === false) result.data.parse = 0;
                    if (result.data.jx === false) result.data.jx = 0;
                }
                if (result.parse === false) result.parse = 0;
                if (result.jx === false) result.jx = 0;
            }
            if (Array.isArray(result)) result = {list:result};
            if (p.op === 'home' && result && Array.isArray(result['class']) && !result.list) result.list = [];
            if (p.op === 'play' ? !(result && (result.url || nestedPlay)) : !Array.isArray(result.list)) throw Error('result');
            return JSON.stringify(result);
        }
        """;
}
