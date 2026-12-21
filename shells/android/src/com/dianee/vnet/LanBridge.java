package com.dianee.vnet;

import android.content.Context;
import android.net.wifi.WifiManager;
import android.util.Log;

import org.json.JSONArray;
import org.json.JSONObject;

import java.io.BufferedReader;
import java.io.InputStreamReader;
import java.net.Inet4Address;
import java.net.InetAddress;
import java.net.NetworkInterface;
import java.io.OutputStream;
import java.net.Socket;
import java.util.ArrayList;
import java.util.Collections;
import java.util.Enumeration;
import java.util.List;
import java.util.concurrent.CountDownLatch;
import java.util.concurrent.TimeUnit;

/**
 * 局域网扫描桥接：网页通过 window.__SHELL__.bridge.scan() 调用。
 * 扫本机 /24 网段的 7862 端口，收集 agent 发现应答。
 */
public class LanBridge {
    private static final String TAG = "VnetLan";
    private static final String MAGIC = "VNET-lan-discover-1";
    private static final int PORT = 7862;
    private final Context ctx;

    public LanBridge(Context ctx) {
        this.ctx = ctx;
    }

    /** 返回 JSON 字符串：{"ok":true,"lan":"192.168.1.5","peers":[{name,os,role,signal,token,id,ip}]} */
    public String scan() {
        String ip = lanIP();
        JSONArray peers = new JSONArray();
        if (ip == null || ip.equals("127.0.0.1")) {
            return "{\"ok\":true,\"lan\":\"\",\"peers\":[]}";
        }
        String[] parts = ip.split("\\.");
        int a = Integer.parseInt(parts[0]);
        int b = Integer.parseInt(parts[1]);
        int c = Integer.parseInt(parts[2]);
        final List<String> results = Collections.synchronizedList(new ArrayList<String>());
        final CountDownLatch latch = new CountDownLatch(254);
        for (int i = 1; i <= 254; i++) {
            final String host = a + "." + b + "." + c + "." + i;
            new Thread(new Runnable() {
                @Override
                public void run() {
                    try {
                        String json = probe(host);
                        if (json != null) results.add(json);
                    } catch (Throwable ignored) {
                    } finally {
                        latch.countDown();
                    }
                }
            }).start();
        }
        try {
            latch.await(6, TimeUnit.SECONDS);
        } catch (InterruptedException e) {
            Thread.currentThread().interrupt();
        }
        for (String j : results) {
            try {
                peers.put(new JSONObject(j));
            } catch (Exception ignored) {
            }
        }
        JSONObject out = new JSONObject();
        try {
            out.put("ok", true);
            out.put("lan", ip);
            out.put("peers", peers);
        } catch (Exception ignored) {
        }
        return out.toString();
    }

    /** 请成员改连主任给的 signal：{"ok":true} */
    public String join(String ip, String signal, String token) {
        boolean ok = false;
        Socket s = null;
        try {
            s = new Socket();
            s.connect(new java.net.InetSocketAddress(ip, PORT), 700);
            s.setSoTimeout(1000);
            OutputStream os = s.getOutputStream();
            os.write((MAGIC + " JOIN " + signal + " " + token + "\n").getBytes("UTF-8"));
            os.flush();
            byte[] buf = new byte[64];
            s.getInputStream().read(buf);
            ok = true;
        } catch (Throwable e) {
            Log.w(TAG, "join " + ip + ": " + e.getMessage());
        } finally {
            if (s != null) try { s.close(); } catch (Exception ignored) {}
        }
        JSONObject out = new JSONObject();
        try { out.put("ok", ok); } catch (Exception ignored) {}
        return out.toString();
    }

    private String probe(String host) {
        Socket s = null;
        try {
            s = new Socket();
            s.connect(new java.net.InetSocketAddress(host, PORT), 250);
            s.setSoTimeout(450);
            OutputStream os = s.getOutputStream();
            os.write((MAGIC + "\n").getBytes("UTF-8"));
            os.flush();
            BufferedReader r = new BufferedReader(new InputStreamReader(s.getInputStream(), "UTF-8"));
            String line = r.readLine();
            if (line == null) return null;
            JSONObject o = new JSONObject(line);
            o.put("ip", host);
            if (!o.has("name")) o.put("name", host);
            if (!o.has("role")) o.put("role", "agent");
            return o.toString();
        } catch (Throwable ignored) {
            return null;
        } finally {
            if (s != null) try { s.close(); } catch (Exception ignored) {}
        }
    }

    private String lanIP() {
        // 优先 WifiManager（拿到的是本机在 WiFi 里的 IP）
        try {
            WifiManager wm = (WifiManager) ctx.getApplicationContext().getSystemService(Context.WIFI_SERVICE);
            if (wm != null) {
                int i = wm.getConnectionInfo().getIpAddress();
                if (i != 0) {
                    return String.format("%d.%d.%d.%d",
                            (i & 0xff), (i >> 8 & 0xff), (i >> 16 & 0xff), (i >> 24 & 0xff));
                }
            }
        } catch (Throwable ignored) {
        }
        // 兜底：遍历网卡
        try {
            Enumeration<NetworkInterface> ifs = NetworkInterface.getNetworkInterfaces();
            while (ifs != null && ifs.hasMoreElements()) {
                NetworkInterface ni = ifs.nextElement();
                if (!ni.isUp() || ni.isLoopback()) continue;
                Enumeration<InetAddress> addrs = ni.getInetAddresses();
                while (addrs.hasMoreElements()) {
                    InetAddress a = addrs.nextElement();
                    if (a instanceof Inet4Address && !a.isLoopbackAddress()
                            && !a.isLinkLocalAddress() && !a.isAnyLocalAddress()) {
                        return a.getHostAddress();
                    }
                }
            }
        } catch (Throwable ignored) {
        }
        return null;
    }
}
