package com.griffin.assistant

import org.json.JSONArray
import org.json.JSONObject
import java.io.BufferedReader
import java.net.HttpURLConnection
import java.net.URL
import java.util.UUID

/** What the voice route answered. */
data class VoiceReply(val kind: String, val reply: String, val handoff: Boolean, val managerName: String, val fallback: String?, val confirmToken: String? = null, val draft: String? = null)

class ApiException(message: String, val status: Int = 0) : Exception(message)

/** Parses the voice route's reply (a pure function, so it is tested without a phone). */
fun parseVoiceReply(body: String): VoiceReply {
    val root = JSONObject(body)
    val d = root.optJSONObject("data") ?: root
    return VoiceReply(d.optString("kind", "conversation"), d.optString("reply", ""), d.optBoolean("handoff", false), d.optString("manager_name", "JJ"), d.optString("fallback").ifEmpty { null }, d.optString("confirm_token").ifEmpty { null }, d.optString("draft").ifEmpty { null })
}

/** A pending approval item returned by GET /api/v1/approvals?status=PENDING. */
data class ApprovalItem(
    val id: String,
    val taskId: String,
    val actionType: String,
    val summary: String,
    val recipient: String = "",
)

/** An open roadblock item returned by GET /api/v1/roadblocks. */
data class RoadblockItem(
    val id: String,
    val taskId: String,
    val question: String,
    val options: List<String>,
    val allowsCustomInput: Boolean,
)

/** Parses GET /api/v1/approvals response (a pure function, tested without a phone). */
fun parseApprovals(body: String): List<ApprovalItem> {
    val root = JSONObject(body)
    val arr = root.optJSONArray("data") ?: JSONArray()
    return (0 until arr.length()).mapNotNull { i ->
        val o = arr.optJSONObject(i) ?: return@mapNotNull null
        val id = o.optString("id")
        if (id.isBlank()) return@mapNotNull null
        val payload = o.optJSONObject("action_payload")
            ?: runCatching { JSONObject(o.optString("action_payload")) }.getOrNull()
        val recipient = payload?.optString("to").orEmpty()
            .ifEmpty { payload?.optString("recipient").orEmpty() }
            .ifEmpty { payload?.optString("recipient_name").orEmpty() }
            .ifEmpty { payload?.optString("company").orEmpty() }
        ApprovalItem(
            id = id,
            taskId = o.optString("task_id"),
            actionType = o.optString("action_type"),
            summary = o.optString("summary"),
            recipient = recipient,
        )
    }
}

/** Parses GET /api/v1/roadblocks response (a pure function, tested without a phone). */
fun parseRoadblocks(body: String): List<RoadblockItem> {
    val root = JSONObject(body)
    val d = root.optJSONObject("data") ?: root
    val arr = d.optJSONArray("roadblocks") ?: JSONArray()
    return (0 until arr.length()).mapNotNull { i ->
        val o = arr.optJSONObject(i) ?: return@mapNotNull null
        val id = o.optString("id")
        if (id.isBlank()) return@mapNotNull null
        val optsArr = o.optJSONArray("options") ?: JSONArray()
        val opts = (0 until optsArr.length()).mapNotNull { j ->
            optsArr.optString(j).takeIf { it.isNotBlank() }
        }
        RoadblockItem(
            id = id,
            taskId = o.optString("task_id"),
            question = o.optString("question"),
            options = opts,
            allowsCustomInput = o.optBoolean("allows_custom_input", true),
        )
    }
}

/** Parses one page of the notification outbox (a pure function, so it is tested without a phone). */
fun parseOutboxPage(body: String): com.griffin.assistant.core.OutboxPage {
    val root = JSONObject(body)
    val d = root.optJSONObject("data") ?: root
    val rows = d.optJSONArray("data") ?: JSONArray()
    val items = (0 until rows.length()).mapNotNull { i ->
        val o = rows.optJSONObject(i) ?: return@mapNotNull null
        val id = o.optString("id")
        val seq = o.optLong("seq", -1)
        if (id.isBlank() || seq < 0) return@mapNotNull null
        com.griffin.assistant.core.OutboxNotice(id, seq, o.optString("kind"), o.optString("entity_id"), o.optString("title"),
            o.optString("body"), o.optString("priority", "NORMAL"), o.optString("action_url"))
    }
    return com.griffin.assistant.core.OutboxPage(d.optLong("cursor", 0), items)
}

/** What the phone can do for Griffin today. Advertised on every heartbeat; the owner can still narrow it on the web. */
val PHONE_CAPABILITIES = listOf("phone_apps", "sms", "calls", "messaging")
/** Granted at registration; advertised on a heartbeat only while the accessibility service is actually on. */
const val PHONE_UI = "phone_ui"

/** Talks to Griffin's API with the owner's own sign-in. All calls block: run them off the main thread. */
class ApiClient(private val store: SecretStore, private val prefs: android.content.SharedPreferences) {
    // A different server (a test stand-in) is honoured only in debug builds, and signing out puts the real one back.
    // A release build ignores any saved address, so a stale test setting can never leave it talking to nothing.
    var apiUrl: String
        get() = (if (BuildConfig.DEBUG) prefs.getString("api_url", null)?.takeIf { it.isNotBlank() } else null) ?: BuildConfig.API_URL
        set(v) = prefs.edit().putString("api_url", v.trim().trimEnd('/')).apply()
    var authUrl: String
        get() = (if (BuildConfig.DEBUG) prefs.getString("auth_url", null)?.takeIf { it.isNotBlank() } else null) ?: BuildConfig.SUPABASE_URL
        set(v) = prefs.edit().putString("auth_url", v.trim().trimEnd('/')).apply()

    /** True while the app is pointed at something other than the real server (debug builds only). */
    val usingTestServer: Boolean get() = apiUrl != BuildConfig.API_URL || authUrl != BuildConfig.SUPABASE_URL

    val signedIn: Boolean get() = store.get("refresh") != null
    var email: String
        get() = prefs.getString("email", "") ?: ""
        private set(v) = prefs.edit().putString("email", v).apply()

    private fun call(method: String, url: String, headers: Map<String, String>, body: String?): Pair<Int, String> =
        try {
            callOnce(method, url, headers, body)
        } catch (e: java.io.IOException) {
            // Say where it could not connect and why, in words (never the request, which may hold a password).
            val host = runCatching { URL(url).let { "${it.host}${if (it.port > 0) ":${it.port}" else ""}" } }.getOrDefault("the server")
            throw ApiException("could not connect to $host (${e.javaClass.simpleName.replace("Exception", "").lowercase().ifEmpty { "network" }})", 0)
        }

    private fun callOnce(method: String, url: String, headers: Map<String, String>, body: String?): Pair<Int, String> {
        val c = (URL(url).openConnection() as HttpURLConnection).apply {
            requestMethod = method
            connectTimeout = 8000
            readTimeout = 20000
            headers.forEach { (k, v) -> setRequestProperty(k, v) }
            if (body != null) {
                doOutput = true
                setRequestProperty("Content-Type", "application/json")
                outputStream.use { it.write(body.toByteArray(Charsets.UTF_8)) }
            }
        }
        val code = c.responseCode
        val stream = if (code in 200..299) c.inputStream else c.errorStream
        val text = stream?.let { BufferedReader(it.reader()).use { r -> r.readText() } } ?: ""
        return code to text
    }

    private fun message(text: String, fallback: String): String =
        try {
            val j = JSONObject(text)
            j.optJSONObject("error")?.optString("message")?.ifEmpty { null } ?: j.optString("error_description").ifEmpty { null } ?: j.optString("msg").ifEmpty { null } ?: fallback
        } catch (_: Exception) {
            fallback
        }

    private fun saveSession(text: String) {
        val j = JSONObject(text)
        store.put("access", j.getString("access_token"))
        store.put("refresh", j.getString("refresh_token"))
        prefs.edit().putLong("expires_at", System.currentTimeMillis() + j.optLong("expires_in", 3600) * 1000).apply()
    }

    /** Signs in with the same email and password as the web app. The password is sent once and not kept. */
    fun signIn(email: String, password: String) {
        val (code, text) = call("POST", "$authUrl/auth/v1/token?grant_type=password", mapOf("apikey" to BuildConfig.SUPABASE_KEY), JSONObject().put("email", email).put("password", password).toString())
        if (code != 200) throw ApiException(message(text, "Sign-in failed (HTTP $code)."), code)
        saveSession(text)
        this.email = email
    }

    fun signOut() {
        store.put("host_token", null)
        store.put("access", null)
        store.put("refresh", null)
        prefs.edit().remove("api_url").remove("auth_url").remove("email").remove("manager_name").remove("expires_at").apply()
    }

    @Synchronized
    private fun token(): String {
        val access = store.get("access")
        if (access != null && System.currentTimeMillis() < prefs.getLong("expires_at", 0) - 60_000) return access
        val refresh = store.get("refresh") ?: throw ApiException("Not signed in.", 401)
        val (code, text) = call("POST", "$authUrl/auth/v1/token?grant_type=refresh_token", mapOf("apikey" to BuildConfig.SUPABASE_KEY), JSONObject().put("refresh_token", refresh).toString())
        if (code != 200) {
            if (code in 400..401) signOut()
            throw ApiException("Your sign-in has expired. Sign in again in the Griffin app.", code)
        }
        saveSession(text)
        return store.get("access") ?: throw ApiException("Not signed in.", 401)
    }

    private fun api(method: String, path: String, body: JSONObject? = null): String {
        val (code, text) = call(method, "$apiUrl$path", mapOf("Authorization" to "Bearer ${token()}"), body?.toString())
        if (code !in 200..299) throw ApiException(message(text, "Griffin answered HTTP $code."), code)
        return text
    }

    /**
     * Registers this phone as a Griffin device the first time, then reports that it is alive. Without this the web
     * app's Devices page never shows the phone. The host token is kept in [SecretStore] and dropped if the owner
     * revokes the device, so the next beat registers a fresh one. Blocks: call it off the main thread.
     */
    fun phoneHeartbeat(withPhoneUi: Boolean = false) {
        var hostToken = store.get("host_token")
        if (hostToken == null) {
            fun register(caps: List<String>) = api("POST", "/api/v1/hosts", JSONObject()
                .put("name", "${android.os.Build.MANUFACTURER} ${android.os.Build.MODEL}".trim()).put("kind", "phone").put("capabilities", JSONArray(caps)))
            val initialCaps = if (withPhoneUi) PHONE_CAPABILITIES + PHONE_UI else PHONE_CAPABILITIES
            val registered = try { register(initialCaps) } catch (e: ApiException) {
                if (e.message?.contains("unknown host capability") == true) register(PHONE_CAPABILITIES) else throw e // an older server
            }
            val reply = JSONObject(registered).let { it.optJSONObject("data") ?: it }
            hostToken = reply.getString("token")
            store.put("host_token", hostToken)
        }
        var advertise = if (withPhoneUi && !serverLacksPhoneUi) PHONE_CAPABILITIES + PHONE_UI else PHONE_CAPABILITIES
        var (code, text) = beat(hostToken, advertise)
        if (code == 400 && text.contains("unknown host capability") && PHONE_UI in advertise) {
            // An older server does not know phone_ui and would reject the whole beat, leaving the phone looking
            // offline. Stay online with what it does know; phone control returns when the server is updated.
            serverLacksPhoneUi = true
            advertise = PHONE_CAPABILITIES
            beat(hostToken, advertise).let { code = it.first; text = it.second }
        }
        if (code == 401) store.put("host_token", null)
        if (code !in 200..299) throw ApiException(message(text, "Device heartbeat failed (HTTP $code)."), code)
    }

    /** Set once a server has refused phone_ui, so later beats do not send it twice. */
    @Volatile private var serverLacksPhoneUi = false

    private fun beat(hostToken: String, caps: List<String>): Pair<Int, String> =
        call("POST", "$apiUrl/api/v1/host/heartbeat", mapOf("Authorization" to "Bearer $hostToken"),
            JSONObject().put("capabilities", JSONArray(caps)).put("version", BuildConfig.VERSION_NAME).toString())

    /** Names of the people an outreach campaign is waiting to hear from (nothing else is ever sent about chats). */
    fun awaitingNames(): List<String> {
        val root = JSONObject(api("GET", "/api/v1/outreach/awaiting"))
        val arr = root.optJSONArray("data") ?: return emptyList()
        return (0 until arr.length()).mapNotNull { arr.optJSONObject(it)?.optString("name")?.takeIf { n -> n.isNotBlank() } }
    }

    /** Tells Griffin a person it is waiting on has answered. */
    fun reportReply(name: String, text: String) {
        api("POST", "/api/v1/outreach/replies", JSONObject().put("name", name).put("text", text.take(2000)))
    }

    /** Forwards an inbound notification or event to Griffin for autonomous triaging. */
    fun postInboundEvent(source: String, packageName: String, title: String, text: String, payload: JSONObject = JSONObject()) {
        val body = JSONObject().apply {
            put("source", source)
            put("package_name", packageName)
            put("title", title.take(500))
            put("text", text.take(4000))
            put("payload", payload)
        }
        val hostToken = store.get("host_token")
        if (hostToken != null) {
            try {
                host("POST", "/api/v1/host/events/inbound", body)
                return
            } catch (_: Exception) {}
        }
        if (signedIn) {
            api("POST", "/api/v1/events/inbound", body)
        }
    }


    // ---- the host protocol, as this phone (the host token, not the owner's sign-in) -----------------------------

    private fun host(method: String, path: String, body: JSONObject? = null, generation: Long? = null): Pair<Int, String> {
        val token = store.get("host_token") ?: throw ApiException("This phone is not registered yet.", 401)
        val headers = mutableMapOf("Authorization" to "Bearer $token", "X-Griffin-Host-Protocol" to "2")
        if (generation != null) headers["X-Griffin-Claim-Generation"] = generation.toString()
        val r = call(method, "$apiUrl$path", headers, body?.toString() ?: if (method == "POST") "{}" else null)
        if (r.first == 401) store.put("host_token", null)
        if (r.first !in 200..299) throw ApiException(message(r.second, "Griffin answered HTTP ${r.first}."), r.first)
        return r
    }

    /** A claimed phone task: its id, the phone job's goal, the approvals granted, and optional automated call parameters. */
    data class PhoneTask(
        val id: String,
        val goal: String,
        val approved: Set<String>,
        val action: String = "",
        val channel: String = "cellular",
        val callMode: String = "automated_bg",
        val number: String = "",
        val recipientName: String = "",
        val message: String = "",
        val callId: String = "",
        val inBackground: Boolean = false,
        val control: PhoneControl? = null,
        val generation: Long = 0,
        val launchPackage: String? = null,
    )

    /** Leases the next task for this phone, or null. Tasks that are not phone jobs are failed back, not run. */
    fun claimPhoneTask(): PhoneTask? {
        val (code, text) = host("POST", "/api/v1/host/claim")
        if (code == 204 || text.isBlank()) return null
        val root = JSONObject(text).let { it.optJSONObject("data") ?: it }
        val task = root.optJSONObject("task") ?: return null
        val id = task.getString("id")
        val generation = task.optLong("claim_generation")
        val payload = task.optJSONObject("input_payload")
            ?: runCatching { JSONObject(task.optString("input_payload")) }.getOrNull()
        if (payload?.optString("kind") == "phone_app_launch") {
            return PhoneTask(id, "Launch app", emptySet(), generation = generation, launchPackage = payload.optString("package"))
        }
        val phoneObj = payload?.optJSONObject("phone")
        val action = phoneObj?.optString("action").orEmpty()
        val goal = phoneObj?.optString("goal").orEmpty().ifEmpty { task.optString("goal").orEmpty() }
        val approved = root.optJSONArray("approved_actions")?.let { a -> (0 until a.length()).map { a.getString(it) }.toSet() } ?: emptySet()
        parsePhoneControl(payload?.optJSONObject("phone_control"))?.let { return PhoneTask(id, "Phone: ${it.action}", approved, action = it.action, control = it, generation = generation) }
        val callActions = setOf("automated_call", "call", "direct_call", "whatsapp_call")
        if (action in callActions) {
            val inBackground = phoneObj?.optBoolean("in_background", false) ?: false
            val channel = phoneObj?.optString("channel").orEmpty().ifEmpty { if (action == "whatsapp_call") "whatsapp" else "cellular" }
            val callMode = phoneObj?.optString("call_mode").orEmpty().ifEmpty { if (inBackground) "automated_bg" else "supervised_listen" }
            val number = phoneObj?.optString("number").orEmpty()
            val recipientName = phoneObj?.optString("recipient_name").orEmpty()
            val message = phoneObj?.optString("message").orEmpty()
            val callId = phoneObj?.optString("call_id").orEmpty()
            return PhoneTask(
                id = id,
                goal = "Call $recipientName: $message",
                approved = approved,
                action = action,
                channel = channel,
                callMode = callMode,
                number = number,
                recipientName = recipientName,
                message = message,
                callId = callId,
                inBackground = inBackground,
                generation = generation,
            )
        }
        val claimed = PhoneTask(id, goal, approved, generation = generation)
        if (goal.isEmpty()) { failTask(claimed, "This phone only runs phone jobs.", retryable = true); return null }
        return claimed
    }

    fun renewLease(task: PhoneTask) { host("POST", "/api/v1/host/tasks/${task.id}/heartbeat", generation = task.generation) }
    fun completeTask(task: PhoneTask, response: String) { host("POST", "/api/v1/host/tasks/${task.id}/complete", JSONObject().put("output", JSONObject().put("response", response)), task.generation) }
    fun completeSpotifyPlay(task: PhoneTask, response: String, query: String) {
        val receipt = JSONObject().put("intent_id", task.id).put("claim_generation", task.generation).put("query", query).put("state", "play_requested")
        host("POST", "/api/v1/host/tasks/${task.id}/complete", JSONObject().put("output", JSONObject().put("response", response).put("receipt", receipt)), task.generation)
    }
    fun completeLaunch(task: PhoneTask) {
        val receipt = JSONObject().put("intent_id", task.id).put("claim_generation", task.generation)
            .put("state", "intent_accepted").put("package", task.launchPackage)
        val output = JSONObject().put("response", "Android accepted the Spotify launch.").put("receipt", receipt)
        host("POST", "/api/v1/host/tasks/${task.id}/complete", JSONObject().put("output", output), task.generation)
    }
    fun failTask(task: PhoneTask, reason: String, retryable: Boolean) { host("POST", "/api/v1/host/tasks/${task.id}/fail", JSONObject().put("reason", reason.take(500)).put("retryable", retryable), task.generation) }
    fun requestApproval(task: PhoneTask, actionType: String, summary: String, payload: JSONObject) {
        host("POST", "/api/v1/host/tasks/${task.id}/approval", JSONObject().put("action_type", actionType).put("summary", summary.take(500)).put("risk_level", "HIGH").put("payload", payload), task.generation)
    }

    /** Asks the server (which holds the model key) what to do next on this screen. */
    fun deviceNext(goal: String, screen: com.griffin.assistant.core.PScreen, done: List<com.griffin.assistant.core.PStep>): com.griffin.assistant.core.PDecision {
        val page = JSONObject().put("url", screen.app).put("title", screen.title).put("text", screen.text.take(4000))
            .put("elements", JSONArray().apply { screen.elements.forEach { put(JSONObject().put("ref", it.ref).put("role", it.role).put("name", it.name).put("value", it.value)) } })
        val (_, text) = host("POST", "/api/v1/host/device/next", JSONObject().put("goal", goal).put("page", page).put("done", com.griffin.assistant.core.PhoneScript.toJson(done)))
        val d = JSONObject(text).let { it.optJSONObject("data") ?: it }
        val step = d.optJSONObject("step")
        return com.griffin.assistant.core.PDecision(
            d.optBoolean("done"), d.optString("result"),
            com.griffin.assistant.core.PStep(step?.optString("kind").orEmpty(), step?.optString("ref").orEmpty(), "", "", step?.optString("text").orEmpty(), step?.optString("url").orEmpty(), step?.optString("note").orEmpty(), step?.optBoolean("final") ?: false),
        )
    }

    fun managerName(): String = JSONObject(api("GET", "/api/v1/settings/manager-name")).let { (it.optJSONObject("data") ?: it).optString("manager_name", "JJ") }
        .also { prefs.edit().putString("manager_name", it).apply() }

    /** The last name seen, for showing the wake phrase without a network call. */
    fun cachedName(): String = prefs.getString("manager_name", "JJ") ?: "JJ"

    private fun historyJson(history: List<Pair<String, String>>) = JSONArray().apply { history.forEach { put(JSONObject().put("role", it.first).put("text", it.second)) } }

    /** A quick spoken answer, or a hand-off when the request is real work. */
    fun voiceTurn(text: String, history: List<Pair<String, String>>, unlocked: Boolean = false): VoiceReply =
        parseVoiceReply(api("POST", "/api/v1/voice/turn", JSONObject().put("text", text).put("history", historyJson(history)).put("unlocked", unlocked)))

    /** Answers a "say yes to confirm" from Griffin (cancel, delete, approve ...) with the owner's yes or no. */
    fun voiceConfirm(token: String, yes: Boolean, unlocked: Boolean): VoiceReply =
        parseVoiceReply(api("POST", "/api/v1/voice/turn", JSONObject().put("unlocked", unlocked).put("confirm", JSONObject().put("token", token).put("yes", yes))))

    /** The owner's aliases, fetched from the server and kept so the phone understands them without a round trip. */
    fun refreshAliases() {
        val data = JSONObject(api("GET", "/api/v1/aliases", null)).let { it.optJSONObject("data") ?: it }
        val m = data.optJSONObject("aliases") ?: JSONObject()
        prefs.edit().putString("aliases", m.toString()).apply()
    }

    fun aliases(): Map<String, String> = try {
        val m = JSONObject(prefs.getString("aliases", "{}") ?: "{}")
        m.keys().asSequence().associateWith { m.getString(it) }
    } catch (_: Exception) { emptyMap() }

    /** Sends real work to the manager with the conversation so far. */
    fun sendMessage(text: String, history: List<Pair<String, String>>) {
        api("POST", "/api/v1/jj/messages", JSONObject().put("message", text).put("history", historyJson(history)).put("idempotency_key", UUID.randomUUID().toString()))
    }

    /** Triggers an autonomous outbound call through Griffin. */
    fun makeAutomatedCall(to: String, recipientName: String, message: String): String {
        val body = JSONObject().apply {
            put("to", to)
            put("recipient_name", recipientName)
            put("message", message)
        }
        return api("POST", "/api/v1/calls/outbound", body)
    }

    /** Records the outcome, recipient reply and notes of an automated cellular call. */
    fun recordCall(to: String, recipientName: String, outcome: String, message: String, reply: String, followup: String = "", callId: String = "") {
        val body = JSONObject().apply {
            put("to", to)
            if (recipientName.isNotBlank()) put("recipient_name", recipientName)
            put("outcome", outcome)
            put("message", message)
            if (reply.isNotBlank()) put("reply", reply)
            if (followup.isNotBlank()) put("followup", followup)
            if (callId.isNotBlank()) put("call_id", callId)
        }
        api("POST", "/api/v1/calls/record", body)
    }

    /** Rows of the notification outbox after [after] (a seq, or "latest" for just the current cursor). */
    fun fetchOutbox(after: String): com.griffin.assistant.core.OutboxPage =
        parseOutboxPage(api("GET", "/api/v1/notifications?after=$after&limit=20"))

    /** Tells Griffin these outbox rows were shown on this phone. */
    fun ackOutbox(ids: List<String>) {
        if (ids.isEmpty()) return
        api("POST", "/api/v1/notifications/ack", JSONObject().put("ids", JSONArray(ids)))
    }

    /** Lists pending approvals so voice-guided approval can read them. */
    fun listPendingApprovals(): List<ApprovalItem> =
        parseApprovals(api("GET", "/api/v1/approvals?status=PENDING"))

    /** Lists open roadblocks so notifications can render up to 3 option buttons. */
    fun listOpenRoadblocks(): List<RoadblockItem> =
        parseRoadblocks(api("GET", "/api/v1/roadblocks"))

    /**
     * Decides an approval from a notification action or voice command.
     * If [approved] is true and [editedText] is non-blank, edits the approval text first via PATCH.
     */
    fun decideApproval(id: String, approved: Boolean, editedText: String? = null) {
        if (approved && !editedText.isNullOrBlank()) {
            api("PATCH", "/api/v1/approvals/$id", JSONObject().put("text", editedText.trim()))
        }
        val decision = if (approved) "APPROVE" else "REJECT"
        api("POST", "/api/v1/approvals/$id/respond", JSONObject().put("decision", decision))
    }

    /** Answers an open roadblock from a notification action or reply. */
    fun respondRoadblock(id: String, answer: String, via: String = "android") {
        api(
            "POST",
            "/api/v1/roadblocks/$id/respond",
            JSONObject().put("answer", answer.trim()).put("via", via),
        )
    }

    /** Streams neural audio MP3 bytes for the given text. Returns null if unreachable. */
    fun fetchNeuralAudio(text: String, voice: String = "ryan"): ByteArray? {
        return try {
            val encoded = java.net.URLEncoder.encode(text, "UTF-8")
            val tok = runCatching { token() }.getOrNull()
            val u = "$apiUrl/api/v1/voice/synthesize?text=$encoded&voice=$voice"
            val conn = (URL(u).openConnection() as HttpURLConnection).apply {
                requestMethod = "GET"
                connectTimeout = 5000
                readTimeout = 15000
                if (tok != null) setRequestProperty("Authorization", "Bearer $tok")
            }
            if (conn.responseCode == 200) {
                conn.inputStream.use { it.readBytes() }
            } else null
        } catch (_: Exception) {
            null
        }
    }
}
