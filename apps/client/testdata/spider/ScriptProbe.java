package dev.mygo;

import java.nio.charset.StandardCharsets;
import org.json.JSONObject;

/** Pure JVM smoke test with synthetic pages and no outbound requests. */
public final class ScriptProbe {
    private static JSONObject run(String engine, String code, String op, String value) throws Exception {
        JSONObject plugin = new JSONObject().put("engine",engine).put("ext","fixture");
        String flag = op.equals("category") ? "1\n{}" : op.equals("search") && value.equals("page2") ? "2" : "hls";
        if (op.equals("category") && value.equals("7")) flag = "2\n{\"area\":\"A B\",\"year\":\"\"}";
        JSONObject args = new JSONObject().put("plugin",plugin).put("op",op).put("flag",flag).put("value",value);
        String json = MoonScriptEngine.run(code.getBytes(StandardCharsets.UTF_8),args,url -> {
            switch (url) {
                case "https://demo.example/shows/detail":
                    return """
                        <h1>正片</h1><em>剧情</em><img src="art.jpg"><p>简介</p><div class="note">更新</div>
                        <span class="meta">2026</span><i></i><span class="meta">中国</span>
                        <span class="meta">甲</span><span class="meta">乙</span>
                        <b data-name="高清">默认</b><b>备用</b><b>bad, a</b>
                        <div class="line-备用"><a data-play="../backup" title="备用集"></a></div>
                        <div class="line-高清"><a href="one"><i>第一集</i></a><a href="two"></a></div>
                        """;
                case "https://demo.example/":
                    return "<a href='/cat/2'>电影</a><a href='/cat/2'>重复</a>";
                case "https://demo.example/first/2?year=2026":
                    return "<a href='/show/3'>首屏</a>";
                case "https://demo.example/browse/7/2?area=A%20B&year=all&sort=time":
                    return "<a href='/series'><span>筛选结果</span></a>";
                case "https://demo.example/grouped":
                    StringBuilder cards = new StringBuilder("<a href='/other'>组外</a>");
                    for (int i=0; i<2; i++) {
                        cards.append("<section>");
                        for (int j=0; j<60; j++)
                            cards.append("<a href='/show/").append(i*60+j)
                                .append("'><span>第").append(i*60+j).append("部</span><img src='/pic'></a>");
                        cards.append("</section>");
                    }
                    return cards.toString();
                case "https://demo.example/lines":
                    return """
                        <h1>完整名称</h1><em>剧情</em><img src='art.jpg'>
                        <b>花絮</b><b>备用一</b><b>预告</b><b>备用二</b><b>正片</b>
                        <div id='line0'><a href='/junk'>花絮</a></div>
                        <div id='line1'><a href='/backup1'>一</a></div>
                        <div id='line2'><a href='/preview'>预告</a></div>
                        <div id='line3'><a href='/backup2'>二</a></div>
                        <div id='line4'><a href='/bad#x'>坏</a><a href='/bad$$$x'>坏</a><a href='/ep'>正片</a></div>
                        """;
                case "https://demo.example/long":
                    StringBuilder html = new StringBuilder("<p>简介</p><li><a href='javascript:void(0)'>广告</a></li>");
                    for (int i=1; i<=1001; i++)
                        html.append("<li><a href='/e/").append(i).append("'><span>第").append(i).append("集</span></a></li>");
                    return html.toString();
                case "https://demo.example/mixed":
                    return "<a href='javascript:void(0)'>无效</a><a href='/watch'>有效</a>";
                case "https://demo.example/table":
                    return "<table><tbody><tr><td><a href='/series'> 剧集 </a></td>"
                        + "<td><img data-src='/poster.jpg'></td><td>更新至2集</td></tr></tbody></table>";
                case "https://demo.example/list/1":
                    return """
                        {"data":{"items":[null,{"name":{},"id":8},{"name":"剧","images":[{"src":"/cover.jpg"}],"id":13,"year":2026,"vod_douban_id":"12345"}]}}
                        """;
                case "https://demo.example/untitled":
                    return "<a href='/clip'> </a>";
                case "https://demo.example/search?q=%E5%90%AF%E8%92%99":
                    return "<div class='list'><article><a href='/play/1'><span>动画</span></a>"
                        + "<mip-img src='/1.jpg'></mip-img><time>3分</time></article></div>";
                case "https://demo.example/play/1":
                    return "<div id='clip' video-src='https://video.example/1.mp4'></div>";
                case "https://demo.example/series":
                    return "<b>预告</b><b>正片</b><div id='line0'><a data-url='/preview'>预告</a></div>"
                        + "<div id='line1'><a data-url='/ep1'>第1集</a><a data-url='/ep2'>第2集</a></div>";
                default: throw new AssertionError(url);
            }
        });
        return new JSONObject(json);
    }
    private static JSONObject first(JSONObject reply) throws Exception {
        return reply.getJSONArray("list").getJSONObject(0);
    }
    private static void check(boolean ok) { if (!ok) throw new AssertionError(); }
    private static void archiveProbe() throws Exception {
        var bytes = new java.io.ByteArrayOutputStream();
        try (var zip = new java.util.zip.ZipOutputStream(bytes)) {
            zip.setComment("fixture");
            for (String name : new String[]{"classes.dex", "assets/a"}) {
                zip.putNextEntry(new java.util.zip.ZipEntry(name));
                zip.write(1);
                zip.closeEntry();
            }
        }
        byte[] jar = bytes.toByteArray();
        check(MoonSpiderArchive.start(jar) == 0);
        byte[] wrapped = new byte[13 + jar.length];
        System.arraycopy(jar, 0, wrapped, 13, jar.length);
        check(MoonSpiderArchive.start(wrapped) == 13);
        var b = java.nio.ByteBuffer.wrap(wrapped).order(java.nio.ByteOrder.LITTLE_ENDIAN);
        int end = wrapped.length - 22 - "fixture".length();
        int directory = end - b.getInt(end + 12);
        b.putInt(end + 16, directory);
        for (int pos = directory; pos < end; pos += 46 + b.getShort(pos + 28)) {
            b.putInt(pos + 42, 13 + b.getInt(pos + 42));
        }
        check(MoonSpiderArchive.start(wrapped) == 13);
        b.putInt(directory + 42, Integer.MAX_VALUE);
        check(MoonSpiderArchive.start(wrapped) == -1 && MoonSpiderArchive.start(new byte[4]) == -1);
    }

    private static void controlBodies() throws Exception {
        String url = "proxy://type=dwnz&id=7";
        String original = new JSONObject().put("url", url).toString();
        String target = "https://cdn.example/video.mp4@Headers={\"X-Test\":\"中文\"}###TS:0";
        String padded = target + " ".repeat(65536 - target.getBytes(StandardCharsets.UTF_8).length);
        for (String text : new String[]{padded, padded + " ", target + "界".repeat(22000),
                "http://cdn.example/video.mp4", "@Headers={}"}) {
            byte[] bytes = text.getBytes(StandardCharsets.UTF_8);
            for (Object body : new Object[]{text, bytes, new java.io.ByteArrayInputStream(bytes)}) {
                String result = MoonSpiderPlayback.controls(original, params -> new Object[]{200, "text/plain", body});
                check((text.equals(padded) ? target : url).equals(new JSONObject(result).getString("url")));
            }
        }
        for (Object body : new Object[]{target, target.getBytes(StandardCharsets.UTF_8)}) {
            String result = MoonSpiderPlayback.controls(original, params -> new Object[]{403, "text/plain", body});
            check(url.equals(new JSONObject(result).getString("url")));
        }
    }

    public static void main(String[] args) throws Exception {
        controlBodies();
        archiveProbe();
        // Compile testdata/spider/Proxy.java alongside this probe for this case.
        if (args.length > 0 && "static-proxy".equals(args[0])) {
            String control = new JSONObject().put("url", "proxy://type=dwnz&id=A%2BB").toString();
            String resolved = MoonSpiderPlayback.controls(control, params ->
                MoonSpiderPlayback.proxy(ScriptProbe.class.getClassLoader(), copy -> {
                    copy.clear();
                    return null;
                }, params));
            check("https://cdn.example/video.mp4".equals(new JSONObject(resolved).getString("url")));
        }
        sessionProbe();
        driveProbe();
        String config = "module.exports={action:function(v){return {type:'menu',option:[{name:'网盘设置',action:v}]}}}";
        JSONObject menu = run("js",config,"action","LoginShow");
        check("LoginShow".equals(menu.getJSONArray("option").getJSONObject(0).getString("action")));
        drpyProbe();
        detailFieldsProbe();
        String home = "module.exports={home:function(){return {class:[{type_id:7,type_name:'剧集'}]}}}";
        check(run("js",home,"home","").getJSONArray("class").length()==1);
        String paged = "module.exports={search:function(w,q,p){return [{vod_id:p,vod_name:w}]}}";
        check(first(run("js", paged, "search", "page2")).getInt("vod_id")==2);
        String drpyHome = "var rule={host:'https://demo.example',class_name:'电影&剧集',class_url:'5&7',searchUrl:'/long',url:'/long',一级:'li;span&&Text;;;a&&href'}";
        check(run("drpy",drpyHome,"home","").getJSONArray("class").length()==2);
        StringBuilder calls = new StringBuilder();
        String replay = MoonSpiderPlayback.resolve("剧/7", () -> {
            calls.append("play");
            return calls.indexOf("剧/7") < 0 ? "{}" : "media";
        }, id -> {calls.append(id); return "detail";});
        check("media".equals(replay) && "play剧/7play".equals(calls.toString()));
        for (String reply : new String[]{"media", "{\"parse\":1}", "{\"error\":\"unavailable\"}"}) {
            check(reply.equals(MoonSpiderPlayback.resolve("7", () -> reply, id -> {throw new AssertionError();})));
        }
        calls.setLength(0);
        MoonSpiderPlayback.resolve("7", () -> {calls.append("p");return "";}, id -> "detail");
        check("pp".equals(calls.toString()));
        check("".equals(MoonSpiderPlayback.resolve("", () -> "", id -> {throw new AssertionError();})));
        String ctrl = "http://127.0.0.1:9979/proxy?type=dwnz&file_id=a%2Bb";
        String redirect = new JSONObject().put("url", ctrl).toString();
        for (String target : new String[]{"https://cdn.example/a.mp4", "http://localhost/private"}) {
            String resolved = MoonSpiderPlayback.controls(redirect, p ->
                new Object[]{302, "text/plain", "", java.util.Map.of("location", target)});
            check((target.startsWith("https://") ? target : ctrl).equals(new JSONObject(resolved).getString("url")));
        }
        String wrapper = "http://127.0.0.1:10079/p/32/null/262144/" +
            java.util.Base64.getUrlEncoder().encodeToString(ctrl.getBytes(StandardCharsets.UTF_8)) + "/01.mp4";
        String link = "https://cdn.example/01.mp4@Headers={\"Referer\":\"https://pan.example/\"}###TS:0";
        String wrapped = new JSONObject().put("data",new JSONObject().put("url",new org.json.JSONArray()
            .put("HD").put(wrapper).put(new JSONObject().put("url",ctrl)))).toString();
        JSONObject played = new JSONObject(MoonSpiderPlayback.controls(wrapped, params -> {
            check("a+b".equals(params.get("file_id")));
            return new Object[]{200,"text/plain",new java.io.ByteArrayInputStream(link.getBytes(StandardCharsets.UTF_8))};
        }));
        org.json.JSONArray streams = played.getJSONObject("data").getJSONArray("url");
        check(link.equals(streams.getString(1)) && link.equals(streams.getJSONObject(2).getString("url")));
        for (String prefix : new String[]{"proxy://", "PROXY://?"}) {
            String original = new JSONObject().put("url", prefix + "type=dwnz&file_id=a%2Bb").toString();
            String resolved = MoonSpiderPlayback.controls(original, params -> {
                check("a+b".equals(params.get("file_id")));
                return new Object[]{200,"text/plain",new java.io.ByteArrayInputStream(link.getBytes(StandardCharsets.UTF_8))};
            });
            check(link.equals(new JSONObject(resolved).getString("url")));
        }
        for (String url : new String[]{"https://other.example/proxy?type=dwnz", "http://127.0.0.1:9979/proxy?type=other",
                "proxy://type=other", "proxy://type=other&type=dwnz", "proxy://type=dwnz#x"}) {
            String original = new JSONObject().put("url",url).toString();
            check(original.equals(MoonSpiderPlayback.controls(original, params -> {throw new AssertionError();})));
        }
        String longRule = """
            var rule = {host:'https://demo.example',searchUrl:'/long',
                搜索:'li;span&&Text;;;a&&href',二级:{content:'p&&Text',lists:'li',list_text:'span&&Text',list_url:'a&&href'}};
            """;
        JSONObject full = first(run("drpy",longRule,"detail","[\"https://demo.example/long\",\"长剧\",\"\"]"));
        String[] eps = full.getString("vod_play_url").split("#");
        check(full.getString("vod_content").equals("简介") && eps.length==1000);
        check(eps[100].equals("第101集$https://demo.example/e/101") && eps[999].endsWith("/e/1000"));
        check(run("drpy",longRule,"search","剧").getJSONArray("list").length()==99);
        String mixed = longRule.replace("/long","/mixed").replace("li;span&&Text;;;a&&href","a;Text;;;href");
        check(first(run("drpy",mixed,"search","剧")).getString("vod_name").equals("有效"));
        String table = """
            var rule={host:'https://demo.example',searchUrl:'/table',
                搜索:'tbody&&tr;td a&&Text;img&&data-src;td:last-child&&Text;td a&&href',
                二级:{tabs:'b',lists:'#line#id a',list_url:'data-url'},
                lazy:function(input){return {url:input,parse:false};}};
            """;
        JSONObject row = first(run("drpy",table,"search","剧集"));
        check(row.getString("vod_name").equals("剧集") && row.getString("vod_remarks").equals("更新至2集"));
        check(row.getString("vod_pic").equals("https://demo.example/poster.jpg"));
        JSONObject episodes = first(run("drpy",table,"detail",row.getString("vod_id")));
        String second = episodes.getString("vod_play_url").split("第2集[$]")[1];
        check(run("drpy",table,"play",second).getString("url").equals("https://demo.example/ep2"));
        String browsing = """
            var rule={host:'https://demo.example',class_parse:'a;Text;href;/cat/(.+)',
                url:'/page/fypage[/first/fyclass?fyfilter]',filter_url:"year={{fl.year or '2026'}}",
                一级:'a;Text;;;href'};
            """;
        var classes = run("drpy",browsing,"home","").getJSONArray("class");
        check(classes.length()==1 && classes.getJSONObject(0).getString("type_id").equals("2"));
        check(first(run("drpy",browsing,"category","2")).getString("vod_name").equals("首屏"));
        String jsonRule = """
            var rule = {host:'https://demo.example',searchUrl:'/list/fypage',detailUrl:'/show/fyid',
                搜索:'json:$.data.items[*];name;images[0].src;;id',二级:{lists:'a'}};
            """;
        JSONObject nested = first(run("drpy",jsonRule,"search","剧"));
        check(nested.getString("vod_pic").equals("https://demo.example/cover.jpg"));
        check(nested.getString("vod_id").contains("/show/13"));
        check(nested.getString("vod_year").equals("2026") && nested.getString("vod_douban_id").equals("12345"));
        check(run("drpy",jsonRule.replace("items[*]","missing"),"search","剧").getJSONArray("list").length()==0);
        JSONObject untitled = first(run("drpy",jsonRule,"detail","[\"https://demo.example/untitled\",\"剧\",\"\"]"));
        check(untitled.getString("vod_play_url").equals("$https://demo.example/clip"));
        String rule = """
            var rule = {title:'示例',host:'https://demo.example',searchUrl:'/search?q=**',
                搜索:'.list&&article;span&&Text;mip-img&&src;time&&Text;a&&href',二级:'*',
                play_parse:true,lazy:'js:fetch_params.headers["user-agent"]=IOS_UA; let page=fetch(input,fetch_params); input=jsp.pdfh(page,"body&&#clip&&video-src");'};
            """;
        JSONObject hit = first(run("drpy",rule,"search","启蒙"));
        check(hit.getString("vod_name").equals("动画") && hit.getString("vod_pic").equals("https://demo.example/1.jpg"));
        String id = hit.getString("vod_id");
        JSONObject detail = first(run("drpy",rule,"detail",id));
        check(id.equals(detail.getString("vod_id")));
        String play = detail.getString("vod_play_url").split("[$]")[1];
        check(run("drpy",rule,"play",play).getString("url").equals("https://video.example/1.mp4"));
        String multi = """
            var rule = {searchUrl:'/find',二级:{tabs:'b',lists:'#line#id a',list_url:'data-url'},
                lazy:function(input,flag){return input+'?from='+flag;}};
            """;
        JSONObject series = first(run("drpy",multi,"detail","[\"https://demo.example/series\",\"剧\",\"窄图\"]"));
        check(series.getString("vod_play_from").equals("预告$$$正片"));
        check(series.getString("vod_play_url").endsWith("$$$第1集$https://demo.example/ep1#第2集$https://demo.example/ep2"));
        check(run("drpy",multi,"play","https://demo.example/ep2").getString("url").endsWith("ep2?from=hls"));
        String js = """
            export default {
                init:function(ext){this.ext=ext;},
                search:function(word){
                    if(typeof Packages!='undefined'||typeof java!='undefined'||typeof getClass!='undefined') throw Error();
                    return [{vod_name:word,vod_id:this.ext}];
                },
                detailContent:function(ids){return JSON.stringify({list:[{vod_id:ids[0]}]});},
                play:function(flag,id){return 'https://video.example/'+flag+'/'+id;}
            };
            """;
        check(first(run("js",js,"search","film")).getString("vod_id").equals("fixture"));
        check(first(run("js",js,"detail","key")).getString("vod_id").equals("key"));
        check(run("js",js,"play","1").getString("url").equals("https://video.example/hls/1"));
        String compat = """
            module.exports = {
              searchContent:function(w,q,p){if(p!=='1'||q!==false) throw Error();return [{vod_id:p,vod_name:w}];},
              detail:function(id){return {vod_id:id,vod_name:'剧',vod_play_url:'正片$abc'};},
              playerContent:function(flag,id){return {url:'https://video.example/'+id,parse:false,jx:false};}
            };
            """;
        check(first(run("js",compat,"search","剧")).getString("vod_id").equals("1"));
        check(first(run("js",compat,"detail","1")).getString("vod_id").equals("1"));
        String nestedAPI = """
            module.exports = {
              search:function(w){return {data:{list:[{vod_id:7,vod_name:w}]}};},
              detail:function(id){return {data:{vod_id:id,vod_name:'剧',vod_play_url:'正片$abc'}};},
              play:function(){return {parse:1,data:{url:'https://video.example/abc'}};}
            };
            """;
        check(first(run("js",nestedAPI,"search","剧")).getInt("vod_id")==7);
        check(first(run("js",nestedAPI,"detail","7")).getString("vod_play_url").equals("正片$abc"));
        JSONObject nestedPlay = run("js",nestedAPI,"play","abc");
        check(nestedPlay.getInt("parse")==1 && !nestedPlay.has("url"));
        check(nestedPlay.getJSONObject("data").getString("url").endsWith("/abc"));
        String lazy = "var rule={searchUrl:'/search',lazy:function(input){return {data:{url:input,jx:true}};}};";
        check(run("drpy",lazy,"play","https://demo.example/page").getJSONObject("data").getBoolean("jx"));
        JSONObject media = run("js",compat,"play","abc");
        check(media.getInt("parse")==0 && media.getInt("jx")==0);
        check(run("js",compat.replace("parse:false","parse:true"),"play","abc").getBoolean("parse"));
        String factory = """
            export default function() {
                return Promise.resolve({
                    init:function(ext){
                        var self=this;
                        return Promise.resolve(ext).then(function(v){self.key=v;});
                    },
                    searchContent:function(q){return Promise.resolve([{vod_id:this.key,vod_name:q}]);},
                    detailContent:function(ids){return {vod_id:ids[0],vod_name:this.key,vod_play_url:'1$abc'};},
                    playerContent:function(flag,id){
                        return Promise.resolve({url:[{name:flag,url:'https://video.example/'+this.key+'/'+id+'.mp4'}]});
                    }
                });
            }
            """;
        check(first(run("js",factory,"search","电影")).getString("vod_id").equals("fixture"));
        String catvod = """
            import { net } from 'catvod';
            export default {
                search: function(q) {
                    return net.req('https://demo.example/list/1').then(function(r){
                        var row = JSON.parse(r.content).data.items[2];
                        return [{vod_id:row.id,vod_name:row.name}];
                    });
                },
                play: function(flag,id) {
                    return net.http('https://demo.example/play/1').then(function(r){
                        return {url:pdfh(r.content,'#clip&&video-src')};
                    });
                }
            };
            """;
        check(first(run("js",catvod,"search","剧")).getInt("vod_id")==13);
        check(run("js",catvod,"play","1").getString("url").equals("https://video.example/1.mp4"));
        for (String arg : new String[]{"'file:///test'", "'https://blocked.example/',{method:'POST'}",
                                       "'https://blocked.example/',{buffer:2}"}) {
            try {
                run("js","module.exports={play:function(){return http("+arg+");}}","play","1");
                throw new AssertionError("invalid HTTP request accepted");
            } catch (IllegalArgumentException expected) {}
        }
        check(first(run("js",factory,"detail","7")).getString("vod_id").equals("7"));
        check(run("js",factory,"play","abc").getJSONArray("url").getJSONObject(0)
            .getString("url").equals("https://video.example/fixture/abc.mp4"));
        check(run("js","export const play = function(flag,id){return 'https://video.example/'+id;};",
            "play","abc").getString("url").equals("https://video.example/abc"));
        for (String failed : new String[]{"Promise.reject('failed')", "new Promise(function(){})"}) {
            try {
                run("js","module.exports={play:function(){return "+failed+";}}","play","abc");
                throw new AssertionError("unresolved play result accepted");
            } catch (IllegalArgumentException expected) {}
        }
        try {
            run("js","function search(){fetch('file:///etc/test')}","search","a");
            throw new AssertionError();
        } catch (org.mozilla.javascript.EcmaError expected) {}
        try {
            run("js","while(true){}","search","a");
            throw new AssertionError();
        } catch (MoonScriptEngine.Timeout expected) {}
        System.out.println("SCRIPT_PROBE_OK");
    }
    private static void drpyProbe() throws Exception {
        String rule = """
            var rule={host:'https://demo.example',class_name:'剧集&广告',class_url:'7&8',
                class_parse:'a;Text;href;/cat/(.+)',class_exclude:'广告|电影|重复',
                url:'/browse/fyclass/fypage?fyfilter',filter_url:"area={{fl.area}}&year={{fl.year or 'all'}}&sort={{fl.sort}}",
                filter_def:{'7':{year:'2024',area:'default',sort:'time'}},一级:'a;span&&Text;img&&src;;href',
                searchUrl:'/mixed',搜索:'*;Text;*;*;*',
                tab_remove:['预告'],tab_exclude:'花絮',tab_order:['正片'],tab_rename:{'正片':'错误'},
                二级:{title:'h1&&Text;em&&Text',img:'img&&src',tabs:'b',lists:'#line#id a',tab_rename:{'正片':'主线'}}};
            """;
        check(run("drpy",rule,"home","").getJSONArray("class").length()==1);
        check(run("drpy",rule.replace("广告|电影|重复","["),"home","").getJSONArray("class").length()==3);
        check(first(run("drpy",rule,"category","7")).getString("vod_name").equals("筛选结果"));
        check(first(run("drpy",rule,"search","剧")).getString("vod_name").equals("有效"));
        String grouped = rule + "rule.homeUrl='/grouped';rule.double=true;rule.推荐='section;*;*;*;*;*';";
        var hits = run("drpy",grouped,"homeVod","").getJSONArray("list");
        check(hits.length()==100 && hits.getJSONObject(99).getString("vod_name").equals("第99部"));
        check(hits.getJSONObject(60).getString("vod_pic").equals("https://demo.example/pic"));
        check(first(run("drpy",grouped+"rule.推荐='*';","homeVod","")).getString("vod_name").equals("第0部"));
        String id = "[\"https://demo.example/lines\",\"简称\",\"图\"]";
        JSONObject detail = first(run("drpy",rule,"detail",id));
        check(detail.getString("vod_name").equals("完整名称") && detail.getString("type_name").equals("剧情"));
        check(detail.getString("vod_pic").equals("https://demo.example/art.jpg"));
        check(detail.getString("vod_play_from").equals("主线$$$备用一$$$备用二"));
        check(detail.getString("vod_play_url").equals("正片$https://demo.example/ep$$$一$https://demo.example/backup1$$$二$https://demo.example/backup2"));
        JSONObject fallback = first(run("drpy",rule,"detail",id.replace("/lines","/series")));
        check(fallback.getString("vod_name").equals("简称") && fallback.getString("vod_pic").equals("图"));
    }

    private static void detailFieldsProbe() throws Exception {
        String rule = """
            var rule={host:"https://demo.example",searchUrl:"/search",
            二级:{title:"h2&&Text||h1&&Text;em&&Text",desc:".note&&Text;.meta:eq(0)&&Text;.meta:eq(1)&&Text;.meta:eq(-2)&&Text;.meta:eq(-1)&&Text",
            img:"img&&data-src||img&&src",content:"p&&Text",tabs:"b",tab_text:"data-name||Text",tab_rename:{"高清":"主线"},
            lists:".line-#idv&&a",list_text:"i&&Text||title",list_url:"data-play||href"}}
            """;
        String id = "[\"https://demo.example/shows/detail\",\"简称\",\"图\"]";
        JSONObject row = first(run("drpy",rule,"detail",id));
        check(row.getString("vod_name").equals("正片") && row.getString("type_name").equals("剧情"));
        check(row.getString("vod_pic").equals("https://demo.example/shows/art.jpg"));
        check(row.getString("vod_content").equals("简介") && row.getString("vod_remarks").equals("更新"));
        check(row.getString("vod_year").equals("2026") && row.getString("vod_area").equals("中国"));
        check(row.getString("vod_actor").equals("甲") && row.getString("vod_director").equals("乙"));
        check(row.getString("vod_play_from").equals("主线$$$备用"));
        check(row.getString("vod_play_url").equals("第一集$https://demo.example/shows/one#$https://demo.example/shows/two$$$备用集$https://demo.example/backup"));
        String indexed = rule.replace(".line-#idv","div[class^=line-]:eq(#id)").replace(".note&&Text;.meta:eq(0)&&Text;",";;");
        row = first(run("drpy",indexed,"detail",id));
        check(!row.has("vod_year") && row.getString("vod_area").equals("中国"));
        check(row.getString("vod_play_url").startsWith("备用集$"));
    }

    private static void driveProbe() {
        if (MoonDriveTarget.rangeSize("bytes 0-0/123", 0, 0) != 123 ||
            MoonDriveTarget.rangeSize("bytes 99-122/123", 99, 122) != 123 ||
            MoonDriveTarget.rangeSize("bytes 1-5/123", 0, 5) != -1 ||
            MoonDriveTarget.rangeSize("bytes 1-5/5", 1, 5) != -1 ||
            MoonDriveTarget.rangeSize("bytes 0-0/*", 0, 0) != -1)
            throw new AssertionError("unexpected range accepted");
        if (!MoonDriveTarget.media("夸克网盘", "https://dl.quark.cn/one.mp4?t=test") ||
            MoonDriveTarget.media("UC 网盘", "https://dl.quark.cn/one.mp4") ||
            MoonDriveTarget.media("夸克网盘", "https://dl.quark.cn.evil.example/one.mp4") ||
            MoonDriveTarget.media("夸克网盘", "https://user@dl.quark.cn/one.mp4"))
            throw new AssertionError("unexpected media authority");
        String provider = MoonDriveTarget.provider("https://pan.quark.cn/s/abcdef?passcode=ab&pwd=cd");
        if (provider == null || !MoonDriveTarget.allows(provider, "https://pan.quark.cn/login")) throw new AssertionError();
        for (String invalid : new String[] {
                "http://pan.quark.cn/", "https://pan.quark.cn@evil.example/",
                "https://pan.quark.cn.evil.example/", "https://127.0.0.1:9978/",
                "https://pan.quark.cn:9443/", "file:///data/data/", "intent://pan.quark.cn/",
                "https://user@pan.quark.cn/", "https://pan.quark.cn%2eevil.example/"
        }) {
            if (MoonDriveTarget.provider(invalid) != null || MoonDriveTarget.allows(provider, invalid))
                throw new AssertionError(invalid);
        }
        for (String path : new String[]{"/s/x?redirect=evil", "/s/%2f", "/s/a#x", "/s/a?pwd=x&pwd=y", "/?pwd=x"}) {
            if (MoonDriveTarget.provider("https://pan.quark.cn" + path) != null) throw new AssertionError(path);
        }
        for (String home : new String[]{"https://drive.uc.cn/", "https://www.alipan.com/", "https://pan.baidu.com/", "https://115.com/"}) {
            if (MoonDriveTarget.provider(home) == null || MoonDriveTarget.allows(provider, home)) throw new AssertionError(home);
            String name = MoonDriveTarget.provider(home);
            if (!home.equals(MoonDriveTarget.home(name)) || !MoonDriveTarget.allows(name, home) ||
                !MoonDriveTarget.isShare(name, home + "s/ABC?pwd=abcd") || MoonDriveTarget.isShare(name, home) ||
                MoonDriveTarget.isShare(name, home + "s/abc?next=x") || MoonDriveTarget.isShare(provider, home + "s/id"))
                throw new AssertionError(home);
        }
        if (!MoonDriveTarget.allows("百度网盘", "https://passport.baidu.com/login") ||
            !MoonDriveTarget.allows("115 网盘", "https://passport.115.com/login") ||
            !MoonDriveTarget.media("百度网盘", "https://d.baidupcs.com/file.mp4") ||
            !MoonDriveTarget.media("115 网盘", "https://d.115cdn.com/file.mp4") ||
            MoonDriveTarget.media("百度网盘", "https://d.115cdn.com/file.mp4") ||
            MoonDriveTarget.allows("115 网盘", "https://115.com.example.org/")) throw new AssertionError();
    }

    private static void sessionProbe() throws Exception {
        class Provider implements AutoCloseable {
            final java.util.concurrent.CountDownLatch closed = new java.util.concurrent.CountDownLatch(1);
            public void close() { closed.countDown(); }
        }
        var timer = new java.util.concurrent.ScheduledThreadPoolExecutor(1);
        try {
            var sessions = new MoonSpiderSessions<Provider>(1, 30000, timer);
            var first = sessions.acquire("a", 100, Provider::new);
            try {
                sessions.acquire("a", 2, Provider::new);
                throw new AssertionError("concurrent use");
            } catch (java.util.concurrent.TimeoutException expected) { }
            sessions.release("a", first, true);
            if (sessions.acquire("a", 100, Provider::new) != first) throw new AssertionError("lost state");
            var other = sessions.acquire("b", 100, Provider::new);
            sessions.release("a", first, true);
            sessions.release("b", other, true);
            if (first.closed.getCount() != 0 || other.closed.getCount() != 1) throw new AssertionError("eviction");
            sessions.release("b", sessions.acquire("b", 100, Provider::new), false);
            if (other.closed.getCount() != 0) throw new AssertionError("failure retained");
            var shortLived = new MoonSpiderSessions<Provider>(1, 5, timer);
            var temporary = shortLived.acquire("a", 100, Provider::new);
            shortLived.release("a", temporary, true);
            if (!temporary.closed.await(2, java.util.concurrent.TimeUnit.SECONDS)) throw new AssertionError("expiry");
        } finally { timer.shutdownNow(); }
    }
}
