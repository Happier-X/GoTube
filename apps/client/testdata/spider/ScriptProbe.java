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
                case "https://demo.example/search?q=%E5%90%AF%E8%92%99":
                    return "<div class='list'><article><a href='/play/1'><span>动画</span></a>"
                        + "<mip-img src='/1.jpg'></mip-img><time>3分</time></article></div>";
                case "https://demo.example/play/1":
                    return "<div id='clip' video-src='https://video.example/1.mp4'></div>";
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
