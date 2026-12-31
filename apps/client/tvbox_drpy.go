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
        if (!key) return "";
        return pdfh(row, key.includes("&&") ? key : "body>*&&" + key);
    }
    function template(url, pg, filters) {
        const first = url.match(/\[([^\[\]]+)\]$/);
        if (first) url = pg === 1 ? first[1] : url.slice(0,first.index);
        return url.split("fypage").join(String(pg))
            .split("fyfilter").join(r.filter_url || "")
            .replace(/\{\{\s*fl\.(\w+)(?:\s+or\s+['"]([^'"]*)['"])?\s*\}\}/g,
                (_, k, fallback) => encodeURIComponent(filters[k] || fallback || ""));
    }
    async function listing(path, spec, pg) {
        const base = urljoin(r.host, path), html = await get(base);
        const keys = spec.split(";"), json = keys[0].startsWith("json:");
        const rows = json ? read(JSON.parse(html), keys[0].slice(5).replace(/\[\*\]$/, "")) : pdfa(html, keys[0]);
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
                if (name && ids[i]) cats.push({type_name:name,type_id:ids[i]});
            });
            if (r.class_parse) {
                const [selector,name,link,pattern] = r.class_parse.split(";");
                const html = await get(urljoin(r.host,r.homeUrl || "/"));
                for (const row of pdfa(html,selector).slice(0,100)) {
                    const href = field(row,link), match = pattern ? href.match(pattern) : [href,href];
                    const label = field(row,name);
                    if (label && match && match[1] && cats.length < 100 && !cats.some(c => c.type_id === match[1]))
                        cats.push({type_name:label,type_id:match[1]});
                }
            }
            return {class:cats,filters:r.filter || {},list:[]};
        },
        homeVod() {
            return r.推荐 ? listing(r.homeUrl || "/", r.推荐 === "*" ? r.一级 : r.推荐, 1) : {list:[]};
        },
        category(id, pg, _, filters) {
            const path = template(r.url,pg,filters).split("fyclass").join(encodeURIComponent(id));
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
                const html = await get(page), names = [], lines = [];
                row.vod_content = field(html,spec.content);
                const tabs = spec.tabs && spec.lists.includes("#id") ? pdfa(html,spec.tabs) : [];
                for (let i=0;i<Math.min(16,tabs.length || 1);i++) {
                    const eps = [];
                    for (const el of pdfa(html,spec.lists.split("#id").join(String(i))).slice(0,1000)) {
                        const name = field(el,spec.list_text || "Text").replace(/[$#]/g,"");
                        let href;
                        try { href = urljoin(page,field(el,spec.list_url || "href")); } catch { continue; }
                        if (href && !href.includes("#") && !href.includes("$$$")) eps.push((name || String(eps.length+1))+"$"+href);
                    }
                    if (!eps.length) continue;
                    names.push((tabs[i] ? field(tabs[i],spec.tab_text || "Text") : row.vod_play_from).replace(/[$#]/g,"") || "线路"+(i+1));
                    lines.push(eps.join("#"));
                }
                row.vod_play_from = names.join("$$$");
                row.vod_play_url = lines.join("$$$");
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
