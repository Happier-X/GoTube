package dev.mygo;

import java.net.URI;
import java.util.regex.Pattern;

// The operator controls share IDs only. No arbitrary login or callback URLs.
final class MoonDriveTarget {
    private static final Pattern SHARE = Pattern.compile(
        "/s/[A-Za-z0-9_-]{1,128}(/folder/[A-Za-z0-9_-]{1,128})?/?");
    private static final Pattern CODE = Pattern.compile(
        "(?:passcode=[A-Za-z0-9_-]{1,16}(?:&pwd=[A-Za-z0-9_-]{1,16})?|pwd=[A-Za-z0-9_-]{1,16})");

    static String provider(String url) {
        try {
            URI u = URI.create(url);
            if (!"https".equals(u.getScheme()) || u.getHost() == null ||
                !u.getHost().equals(u.getRawAuthority()) || u.getRawFragment() != null ||
                !("/".equals(u.getRawPath()) || SHARE.matcher(u.getRawPath()).matches()) ||
                (u.getRawQuery() != null && ("/".equals(u.getRawPath()) ||
                    !CODE.matcher(u.getRawQuery()).matches()))) return null;
            switch (u.getHost()) {
                case "pan.quark.cn": return "夸克网盘";
                case "drive.uc.cn": return "UC 网盘";
                case "www.alipan.com": case "alipan.com":
                case "www.aliyundrive.com": case "aliyundrive.com": return "阿里云盘";
                default: return null;
            }
        } catch (IllegalArgumentException e) { return null; }
    }

    static boolean media(String provider, String url) {
        if (url == null || url.length() > 16384 || url.indexOf('\\') >= 0) return false;
        try {
            URI u = URI.create(url);
            String host = u.getHost();
            if (!"https".equals(u.getScheme()) || host == null || !host.equals(u.getRawAuthority())
                    || u.getRawFragment() != null || u.getRawPath().isEmpty()) return false;
            switch (provider) {
                case "夸克网盘": return host.endsWith(".quark.cn") || host.endsWith(".quarkpan.cn");
                case "UC 网盘": return host.endsWith(".uc.cn") || host.endsWith(".ucweb.com");
                case "阿里云盘": return host.endsWith(".alipan.com") || host.endsWith(".aliyundrive.com")
                        || host.endsWith(".aliyundrive.net") || host.endsWith(".alipan.net");
                default: return false;
            }
        } catch (IllegalArgumentException e) { return false; }
    }

    static long rangeSize(String header, long start, long end) {
        String prefix = "bytes " + start + "-" + end + "/";
        if (start < 0 || end < start || header == null || !header.startsWith(prefix)) return -1;
        try {
            long total = Long.parseLong(header.substring(prefix.length()));
            return total > end && total <= (1L << 42) ? total : -1;
        } catch (NumberFormatException e) { return -1; }
    }

    static boolean allows(String provider, String url) {
        try {
            URI u = URI.create(url);
            String host = u.getHost();
            if (!"https".equals(u.getScheme()) || host == null ||
                !host.equals(u.getRawAuthority())) return false;
            switch (provider) {
                case "夸克网盘":
                    return host.equals("pan.quark.cn") || host.equals("uop.quark.cn") ||
                        host.equals("su.quark.cn") || host.equals("account.quark.cn");
                case "UC 网盘":
                    return host.equals("drive.uc.cn") || host.equals("account.uc.cn");
                case "阿里云盘":
                    return host.equals("www.alipan.com") || host.equals("alipan.com") ||
                        host.equals("www.aliyundrive.com") || host.equals("aliyundrive.com") ||
                        host.equals("auth.alipan.com") || host.equals("auth.aliyundrive.com");
                default: return false;
            }
        } catch (IllegalArgumentException e) { return false; }
    }
}
