package main

func desktopRule(source string) string {
	return `// Only the pinned rule is compiled. It uses the same host and request budget
// as managed JS modules. Never load a subscription's remote interpreter.
function urljoin(base, path) {
    if (!path) return "";
    const u = new URL(String(path), base);
    if (u.protocol !== "https:" || u.username || u.password) throw Error("invalid link");
    return u.href;
}
function pd(html, css, base) { return urljoin(base || rule.host, pdfh(html, css)); }
const jsp = {pdfa, pdfh, pd};
const PC_UA = "", MOBILE_UA = "", IOS_UA = "";
` + source + `
export default (() => {
    const r = rule;
    const get = async page => (await http(page)).content;
    function read(row, key) {
        if (!key) return "";
        for (const k of key.replace(/^\$\.?/, "").replace(/\[(\d+)\]/g, ".$1").split(".")) {
            if (k && (row == null || !Object.prototype.hasOwnProperty.call(row, k))) return "";
            if (k) row = row[k];
        }
        return row == null ? "" : row;
    }
    function field(row, key) {
        if (typeof key !== "string" || !key || key.length > 512) return "";
        for (const option of key.split("||",8)) {
            const k = option.trim();
            if (!k || k === "*") continue;
            const value = pdfh(row, k.includes("&&") ? k : "body>*&&" + k).trim();
            if (value) return value;
        }
        return "";
    }
    // A page-provided tab name may only fill one plain selector token.
    function listSelector(lists,index,name) {
        if (lists.includes("#idv") && !/^[A-Za-z0-9_\u3400-\u9fff-]{1,64}$/.test(name)) return "";
        return lists.split("#idv").join(name).split("#id").join(String(index));
    }
    function template(url, pg, filters) {
        const first = url.match(/\[([^\[\]]+)\]$/);
        if (first) url = pg === 1 ? first[1] : url.slice(0,first.index);
        return url.split("fypage").join(String(pg))
            .split("fyfilter").join(r.filter_url || "")
            .replace(/\{\{\s*fl\.(\w+)(?:\s+or\s+['"]([^'"]*)['"])?\s*\}\}/g,
                (_, k, fallback) => encodeURIComponent(filters[k] || fallback || ""));
    }
    function excluded(pattern, name) {
        if (!pattern) return false;
        try { return new RegExp(pattern).test(name); } catch { return false; }
    }
    function htmlRows(html, group, selector) {
        if (!group) return pdfa(html, selector);
        const rows = [];
        for (const section of pdfa(html,group).slice(0,100)) {
            rows.push(...pdfa(section,selector).slice(0,100-rows.length));
            if (rows.length === 100) break;
        }
        return rows;
    }
    async function listing(path, spec, pg, grouped = false) {
        const base = urljoin(r.host, path), html = await get(base);
        const keys = spec.split(";").map(k => k.trim());
        const group = grouped && keys.length >= 6 ? keys.shift() : "";
        // A recommendation or search rule can inherit individual fields from 一级.
        if (spec !== r.一级 && typeof r.一级 === "string") {
            const defaults = r.一级.split(";");
            keys.forEach((k,i) => { if (k === "*") keys[i] = defaults[i] || ""; });
        }
        const json = keys[0].startsWith("json:");
        const rows = json ? read(JSON.parse(html), keys[0].slice(5).replace(/\[\*\]$/, "")) : htmlRows(html,group,keys[0]);
        const list = [];
        if (!Array.isArray(rows)) return {list};
        for (const row of rows.slice(0,100)) {
            const f = i => json ? read(row, keys[i]) : field(row, keys[i]);
            const label = f(1), target = f(4);
            if (typeof label !== "string" || !["string","number"].includes(typeof target)) continue;
            const title = label.trim();
            let link = String(target).trim(), pic = "", page;
            if (!title || !link) continue;
            if (r.detailUrl && !/^(https:|\/)/.test(link)) link = r.detailUrl.split("fyid").join(link);
            try { page = urljoin(base, link); } catch { continue; }
            try { pic = urljoin(base, f(2)); } catch {}
            const item = {vod_id:JSON.stringify([page,title,pic]), vod_name:title, vod_pic:pic, vod_remarks:String(f(3))};
            if (json && /^\d{4}$/.test(row.vod_year || row.year)) item.vod_year = String(row.vod_year || row.year);
            if (json && /^[1-9]\d{0,14}$/.test(row.vod_douban_id || row.douban_id))
                item.vod_douban_id = String(row.vod_douban_id || row.douban_id);
            list.push(item);
        }
        return {page:pg, list};
    }
    return {
        async home() {
            const cats = [], ids = String(r.class_url || "").split("&");
            String(r.class_name || "").split("&").slice(0,100).forEach((name,i) => {
                if (name && ids[i] && !excluded(r.class_exclude,name)) cats.push({type_name:name,type_id:ids[i]});
            });
            if (r.class_parse) {
                const [selector,name,link,pattern] = r.class_parse.split(";");
                const html = await get(urljoin(r.host,r.homeUrl || "/"));
                for (const row of pdfa(html,selector).slice(0,100)) {
                    const href = field(row,link), match = pattern ? href.match(pattern) : [href,href];
                    const label = field(row,name);
                    if (label && !excluded(r.class_exclude,label) && match && match[1] && cats.length < 100 && !cats.some(c => c.type_id === match[1]))
                        cats.push({type_name:label,type_id:match[1]});
                }
            }
            return {class:cats,filters:r.filter || {},list:[]};
        },
        homeVod() {
            if (!r.推荐) return {list:[]};
            return listing(r.homeUrl || "/", r.推荐 === "*" ? r.一级 : r.推荐, 1, r.double && r.推荐 !== "*");
        },
        category(id, pg, _, filters) {
            const selected = {...(r.filter_def || {})[id], ...filters};
            const path = template(r.url,pg,selected).split("fyclass").join(encodeURIComponent(id));
            return listing(path, r.一级, pg);
        },
        search(word, _, pg) {
            const path = template(r.searchUrl,pg,{}).split("**").join(encodeURIComponent(word));
            return listing(path, !r.搜索 || r.搜索 === "*" ? r.一级 : r.搜索, pg);
        },
        async detail(id) {
            const [page,title,pic] = JSON.parse(id), spec = r.二级;
            const row = {vod_id:id,vod_name:title,vod_pic:pic,vod_play_from:r.title || "默认"};
            if (spec === "*") row.vod_play_url = "正片$"+page;
            else {
                const html = await get(page), routes = [];
                const [nameKey,typeKey] = String(spec.title || "").split(";");
                row.vod_name = field(html,nameKey) || title;
                if (typeKey) row.type_name = field(html,typeKey);
                // Keep empty slots: ";;.area&&Text" supplies only the region.
                const desc = String(spec.desc || "").split(";");
                ["remarks","year","area","actor","director"].forEach((key,i) => {
                    const value = field(html,desc[i]);
                    if (value) row["vod_"+key] = value;
                });
                try { row.vod_pic = urljoin(page,field(html,spec.img)) || pic; } catch {}
                row.vod_content = field(html,spec.content);
                const tabs = spec.tabs && spec.lists.includes("#id") ? pdfa(html,spec.tabs) : [];
                const remove = spec.tab_remove ?? r.tab_remove, rename = spec.tab_rename ?? r.tab_rename;
                const priority = spec.tab_order ?? r.tab_order;
                const order = Array.isArray(priority) ? priority : [];
                for (let i=0;i<Math.min(16,tabs.length || 1);i++) {
                    // Keep the document index until the episodes have been read.
                    const original = (tabs[i] ? field(tabs[i],spec.tab_text || "Text") : row.vod_play_from).trim() || "线路"+(i+1);
                    if (excluded(spec.tab_exclude ?? r.tab_exclude,original) || (Array.isArray(remove) && remove.includes(original))) continue;
                    const eps = [];
                    const selector = listSelector(spec.lists,i,original);
                    if (!selector) continue;
                    for (const el of pdfa(html,selector).slice(0,1000)) {
                        const name = field(el,spec.list_text || "Text").replace(/[$#]/g,"").trim();
                        let href;
                        try { href = urljoin(page,field(el,spec.list_url || "href")); } catch { continue; }
                        // A generated number must not be used for cross-route matching.
                        if (href && href.length <= 8192 && !href.includes("#") && !href.includes("$$$")) eps.push(name+"$"+href);
                    }
                    if (!eps.length) continue;
                    const alias = rename && rename[original];
                    const name = (typeof alias === "string" && alias || original).replace(/[$#]/g,"").trim() || "线路"+(i+1);
                    const rank = order.indexOf(original);
                    routes.push({name, line:eps.join("#"), rank:rank < 0 ? order.length : rank});
                }
                routes.sort((a,b) => a.rank-b.rank);
                row.vod_play_from = routes.map(route => route.name).join("$$$");
                row.vod_play_url = routes.map(route => route.line).join("$$$");
            }
            return {list:[row]};
        },
        async play(flag,input) {
            if (typeof r.lazy === "function") return await r.lazy.call(r,input,flag);
            if (typeof r.lazy === "string" && r.lazy.startsWith("js:")) {
                eval(r.lazy.slice(3));
            } else if (r.play_parse) throw Error("missing lazy");
            return typeof input === "string" ? {url:input} : input;
        }
    };
})();
`
}
