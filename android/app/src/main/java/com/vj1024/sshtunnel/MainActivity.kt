package com.vj1024.sshtunnel

import android.Manifest
import android.annotation.SuppressLint
import android.app.Activity
import android.content.Intent
import android.content.pm.PackageManager
import android.net.Uri
import android.os.Build
import android.os.Bundle
import android.provider.OpenableColumns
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
import java.io.ByteArrayOutputStream
import java.io.InputStream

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

    /** Answers a UI call: payload is JSON on success, the error text otherwise. */
    private fun answer(callbackId: String, ok: Boolean, payload: String) {
        postToPage(
            "window.__sshTunnel&&window.__sshTunnel.onResult(" +
                "${JSONObject.quote(callbackId)},$ok,${JSONObject.quote(payload)})",
        )
    }

    private val onEvent = { json: String ->
        postToPage("window.__sshTunnel&&window.__sshTunnel.onEvent(${JSONObject.quote(json)})")
    }

    /** Entry point for the UI. Methods run on the WebView's JavaBridge thread. */
    private inner class Bridge {
        @JavascriptInterface
        fun call(method: String, paramsJson: String, callbackId: String) {
            if (method == "platform.importPrivateKey") {
                // The picker needs this activity; onActivityResult answers the call.
                runOnUiThread { pickKeyFile(callbackId) }
                return
            }
            val reply = runCatching { Core.call(method, paramsJson) }
            answer(callbackId, reply.isSuccess, reply.getOrElse { e -> e.message ?: e.toString() })
        }
    }

    // The UI call waiting for the system file picker, if any.
    private var keyPickCallback: String? = null

    /** Lets the user choose a private key anywhere the system file picker
     *  reaches. Its text goes to the UI call, not a reference to the file. */
    private fun pickKeyFile(callbackId: String) {
        keyPickCallback = callbackId
        try {
            startActivityForResult(
                Intent(Intent.ACTION_OPEN_DOCUMENT).addCategory(Intent.CATEGORY_OPENABLE).setType("*/*"),
                REQUEST_PICK_KEY,
            )
        } catch (e: Exception) {
            keyPickCallback = null
            answer(callbackId, false, e.message ?: e.toString())
        }
    }

    @Deprecated("Deprecated in Java")
    override fun onActivityResult(requestCode: Int, resultCode: Int, data: Intent?) {
        super.onActivityResult(requestCode, resultCode, data)
        if (requestCode != REQUEST_PICK_KEY) return
        val callbackId = keyPickCallback ?: return
        keyPickCallback = null
        val uri = data?.data
        if (resultCode != RESULT_OK || uri == null) {
            answer(callbackId, true, "null") // the user backed out
            return
        }
        try {
            val content = contentResolver.openInputStream(uri)?.use { input -> readKeyText(input) }
                ?: throw IllegalStateException(getString(R.string.key_unreadable))
            answer(callbackId, true, JSONObject().put("path", displayName(uri)).put("content", content).toString())
        } catch (e: Exception) {
            answer(callbackId, false, e.message ?: e.toString())
        }
    }

    /** Reads at most as much as a private key can plausibly take. */
    private fun readKeyText(input: InputStream): String {
        val out = ByteArrayOutputStream()
        val buffer = ByteArray(8192)
        while (true) {
            val n = input.read(buffer)
            if (n < 0) break
            out.write(buffer, 0, n)
            if (out.size() > MAX_KEY_BYTES) throw IllegalStateException(getString(R.string.key_too_large))
        }
        return out.toString("UTF-8")
    }

    private fun displayName(uri: Uri): String =
        try {
            contentResolver.query(uri, arrayOf(OpenableColumns.DISPLAY_NAME), null, null, null)?.use { c ->
                if (c.moveToFirst()) c.getString(0) else null
            } ?: (uri.lastPathSegment ?: "key")
        } catch (_: Exception) {
            uri.lastPathSegment ?: "key"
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
        const val REQUEST_PICK_KEY = 1
        const val MAX_KEY_BYTES = 256 * 1024
    }
}
