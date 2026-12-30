package dev.mygo;

import java.nio.charset.StandardCharsets;
import org.json.JSONObject;

/** Pure JVM smoke test with synthetic pages and no outbound requests. */
public final class ScriptProbe {
    private static JSONObject run(String engine, String code, String op, String value) throws Exception {
        JSONObject plugin = new JSONObject().put("engine",engine).put("ext","fixture");
        JSONObject args = new JSONObject().put("plugin",plugin).put("op",op).put("flag","hls").put("value",value);
        String json = MoonScriptEngine.run(code.getBytes(StandardCharsets.UTF_8),args,url -> {
            switch (url) {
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
    public static void main(String[] args) throws Exception {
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
}
