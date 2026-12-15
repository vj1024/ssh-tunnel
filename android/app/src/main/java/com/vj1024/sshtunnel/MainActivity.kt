package com.vj1024.sshtunnel

import android.Manifest
import android.annotation.SuppressLint
import android.app.Activity
import android.content.Intent
import android.content.pm.PackageManager
import android.net.Uri
import android.os.Build
import android.os.Bundle
import android.view.ViewGroup
import android.webkit.JavascriptInterface
import android.webkit.RenderProcessGoneDetail
import android.webkit.WebResourceRequest
import android.webkit.WebResourceResponse
import android.webkit.WebSettings
import android.webkit.WebView
import android.webkit.WebViewClient
import androidx.webkit.WebViewAssetLoader
import org.json.JSONObject
import java.io.ByteArrayInputStream

/**
 * Hosts the shared web UI in a WebView. The UI talks to the engine through
 * [Bridge]; the contract with src/api/transport.ts is:
 *
 *   window.AndroidBridge.call(method, paramsJson, callbackId)
 *   window.__sshTunnel.onResult(callbackId, ok, payload)   payload: JSON or error text
 *   window.__sshTunnel.onEvent(eventJson)
 */
class MainActivity : Activity() {
    private lateinit var web: WebView

    // False once the WebView is on its way out. Engine events arrive on other
    // threads; this keeps a late one from touching a destroyed WebView.
    private var pageAlive = false
    private var pageLoaded = false

    /** The bundled UI is served from this https:// origin, which the WebView
     *  treats as secure (clipboard, no mixed-content warnings). */
    private val assetLoader by lazy {
        WebViewAssetLoader.Builder().addPathHandler("/", WebViewAssetLoader.AssetsPathHandler(this)).build()
    }

    @SuppressLint("SetJavaScriptEnabled")
    override fun onCreate(savedInstanceState: Bundle?) {
        super.onCreate(savedInstanceState)
        Core.init(this)

        web = WebView(this)
        setContentView(web)
        with(web.settings) {
            javaScriptEnabled = true
            domStorageEnabled = true
            allowFileAccess = false
            allowContentAccess = false
            mixedContentMode = WebSettings.MIXED_CONTENT_NEVER_ALLOW
            mediaPlaybackRequiresUserGesture = true
        }
        web.addJavascriptInterface(Bridge(), "AndroidBridge")
        web.webViewClient = object : WebViewClient() {
            override fun shouldInterceptRequest(view: WebView, request: WebResourceRequest): WebResourceResponse? {
                if (request.url.host == ASSETS_HOST) return assetLoader.shouldInterceptRequest(request.url)
                // Nothing but our own bundle may load inside this WebView.
                return WebResourceResponse("text/plain", "utf-8", ByteArrayInputStream(ByteArray(0)))
            }

            override fun shouldOverrideUrlLoading(view: WebView, request: WebResourceRequest): Boolean {
                if (request.url.host == ASSETS_HOST) return false
                request.url.toString().let { if (it.startsWith("http://") || it.startsWith("https://")) openInBrowser(it) }
                return true
            }

            override fun onPageFinished(view: WebView, url: String) {
                pageLoaded = true
            }

            override fun onRenderProcessGone(view: WebView, detail: RenderProcessGoneDetail): Boolean {
                // The renderer died, most likely out of memory. The WebView is
                // unusable from here on: rebuild the activity. The tunnels run
                // in the service and are not affected.
                pageAlive = false
                recreate()
                return true
            }
        }
        pageAlive = true
        web.loadUrl("https://$ASSETS_HOST/index.html")
        requestNotificationPermission()
    }

    override fun onStart() {
        super.onStart()
        Core.addListener(onEvent)
        // Coming back after being stopped: the page pulls the current state,
        // because events raised meanwhile never reached it. On the first
        // start the page is still loading and boots on its own.
        if (pageLoaded) Core.resync()
    }

    override fun onStop() {
        Core.removeListener(onEvent)
        super.onStop()
    }

    override fun onDestroy() {
        pageAlive = false
        Core.removeListener(onEvent)
        if (::web.isInitialized) {
            (web.parent as? ViewGroup)?.removeView(web)
            web.destroy()
        }
        super.onDestroy()
    }

    @Deprecated("Deprecated in Java")
    override fun onBackPressed() {
        // Leaving the screen keeps the tunnels running in the background.
        if (web.canGoBack()) web.goBack() else moveTaskToBack(true)
    }

    private fun postToPage(script: String) {
        runOnUiThread { if (pageAlive) web.evaluateJavascript(script, null) }
    }

    private val onEvent = { json: String ->
        postToPage("window.__sshTunnel&&window.__sshTunnel.onEvent(${JSONObject.quote(json)})")
    }

    /** Entry point for the UI. Methods run on the WebView's JavaBridge thread. */
    private inner class Bridge {
        @JavascriptInterface
        fun call(method: String, paramsJson: String, callbackId: String) {
            val reply = runCatching { Core.call(method, paramsJson) }
            val payload = reply.getOrElse { e -> e.message ?: e.toString() }
            postToPage(
                "window.__sshTunnel&&window.__sshTunnel.onResult(" +
                    "${JSONObject.quote(callbackId)},${reply.isSuccess},${JSONObject.quote(payload)})",
            )
        }
    }

    private fun openInBrowser(url: String) {
        try {
            startActivity(Intent(Intent.ACTION_VIEW, Uri.parse(url)))
        } catch (_: Exception) {
            // No browser installed; nothing sensible to do.
        }
    }

    /** Without this the foreground notification is invisible on Android 13+. */
    private fun requestNotificationPermission() {
        if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.TIRAMISU &&
            checkSelfPermission(Manifest.permission.POST_NOTIFICATIONS) != PackageManager.PERMISSION_GRANTED
        ) {
            requestPermissions(arrayOf(Manifest.permission.POST_NOTIFICATIONS), 0)
        }
    }

    private companion object {
        const val ASSETS_HOST = WebViewAssetLoader.DEFAULT_DOMAIN
    }
}
