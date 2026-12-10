package com.griffin.assistant

import android.app.PendingIntent
import android.content.Context
import android.content.Intent
import android.hardware.camera2.CameraManager
import android.media.AudioManager
import android.net.Uri
import android.os.Bundle
import android.telecom.TelecomManager
import android.telephony.SmsManager
import java.util.Calendar

/** Does what the owner asked on this phone. Every method says what it did, so it can be spoken back. */
class Actions(private val context: Context) {
    private val telecom get() = context.getSystemService(Context.TELECOM_SERVICE) as TelecomManager

    sealed class ActionResult {
        data class Started(val message: String, val target: String) : ActionResult()
        data class Completed(val message: String, val receipt: String) : ActionResult()
        data class Failed(val error: String, val retryable: Boolean = false) : ActionResult()
        data class Unknown(val reason: String) : ActionResult()

        val isSuccess: Boolean get() = this is Started || this is Completed
    }

    fun callWithResult(number: String): ActionResult = try {
        telecom.placeCall(Uri.fromParts("tel", number, null), Bundle())
        ActionResult.Started("Placing phone call to $number", number)
    } catch (e: SecurityException) {
        ActionResult.Failed("Permission to make phone calls is required.", retryable = false)
    } catch (e: Exception) {
        ActionResult.Failed("Could not place the call: ${e.message}", retryable = false)
    }

    fun call(number: String): String? = when (val res = callWithResult(number)) {
        is ActionResult.Started, is ActionResult.Completed -> null
        is ActionResult.Failed -> res.error
        is ActionResult.Unknown -> res.reason
    }

    fun callWhatsAppWithResult(match: Contacts.Match): ActionResult {
        val dataId = match.whatsAppDataId
        if (dataId != null) {
            try {
                val intent = Intent(Intent.ACTION_VIEW).apply {
                    setDataAndType(
                        Uri.parse("content://com.android.contacts/data/$dataId"),
                        "vnd.android.cursor.item/vnd.com.whatsapp.voip.call"
                    )
                    setPackage("com.whatsapp")
                    flags = Intent.FLAG_ACTIVITY_NEW_TASK
                }
                context.startActivity(intent)
                return ActionResult.Started("Calling ${match.name} on WhatsApp.", match.name)
            } catch (_: Exception) {}
        }
        val digits = match.number.filter { it.isDigit() }
        if (digits.isNotEmpty()) {
            val formatted = if (digits.length == 10) "91$digits" else digits
            try {
                val intent = Intent(Intent.ACTION_VIEW, Uri.parse("https://api.whatsapp.com/send?phone=$formatted")).apply {
                    setPackage("com.whatsapp")
                    flags = Intent.FLAG_ACTIVITY_NEW_TASK
                }
                context.startActivity(intent)
                return ActionResult.Started("Opening WhatsApp with ${match.name} to call.", match.name)
            } catch (e: Exception) {
                return ActionResult.Failed("Could not open WhatsApp for ${match.name}: ${e.message}", retryable = false)
            }
        }
        return ActionResult.Failed("Could not find a valid number or WhatsApp data ID for ${match.name}.", retryable = false)
    }

    fun callWhatsApp(who: String): String? {
        val resolution = Contacts.resolveWhatsApp(context, who)
        return when (resolution) {
            is Contacts.Resolution.Resolved -> when (val res = callWhatsAppWithResult(resolution.match)) {
                is ActionResult.Started -> res.message
                is ActionResult.Completed -> res.message
                is ActionResult.Failed -> res.error
                is ActionResult.Unknown -> res.reason
            }
            is Contacts.Resolution.Ambiguous -> {
                val candidates = resolution.candidates.take(5).joinToString(", ") { it.name }
                "Ambiguous contact name '$who'. Found multiple matches: $candidates. Please clarify."
            }
            is Contacts.Resolution.NotFound -> "I could not find $who in your WhatsApp contacts."
            is Contacts.Resolution.PermissionDenied -> "I need the permission to access your contacts."
        }
    }

    fun sendSmsWithResult(number: String, message: String): ActionResult = try {
        val sms = context.getSystemService(SmsManager::class.java)
        val parts = sms.divideMessage(message)
        if (parts.size > 1) sms.sendMultipartTextMessage(number, null, parts, null, null) else sms.sendTextMessage(number, null, message, null, null)
        ActionResult.Completed("SMS sent to $number.", "sms_sent:$number")
    } catch (e: SecurityException) {
        ActionResult.Failed("Permission to send text messages is required.", retryable = false)
    } catch (e: Exception) {
        ActionResult.Failed("Could not send SMS: ${e.message}", retryable = false)
    }

    fun sendSms(number: String, message: String): String? = when (val res = sendSmsWithResult(number, message)) {
        is ActionResult.Started, is ActionResult.Completed -> null
        is ActionResult.Failed -> res.error
        is ActionResult.Unknown -> res.reason
    }

    fun answer(): String? = try {
        telecom.acceptRingingCall()
        null
    } catch (e: SecurityException) {
        "I need the permission to answer calls."
    } catch (e: Exception) {
        "There is no call to answer."
    }

    @Suppress("DEPRECATION")
    fun reject(): String? = try {
        if (telecom.endCall()) null else "There is no call to end."
    } catch (e: SecurityException) {
        "I need the permission to end calls."
    } catch (e: Exception) {
        "There is no call to end."
    }

    /** Timers and alarms belong to the phone's own Clock app: it rings reliably, shows in the clock, and the owner can edit it there. */
    private fun clockIntent(intent: Intent, done: String): String = try {
        context.startActivity(intent.putExtra(android.provider.AlarmClock.EXTRA_SKIP_UI, true).addFlags(Intent.FLAG_ACTIVITY_NEW_TASK))
        done
    } catch (e: Exception) {
        "I could not reach your Clock app."
    }

    fun timer(seconds: Int, label: String? = null): String = clockIntent(
        Intent(android.provider.AlarmClock.ACTION_SET_TIMER).putExtra(android.provider.AlarmClock.EXTRA_LENGTH, seconds)
            .apply { if (!label.isNullOrBlank()) putExtra(android.provider.AlarmClock.EXTRA_MESSAGE, label) },
        "Timer set for ${spokenDuration(seconds)} in your Clock app.",
    )

    /** [days] uses java.util.Calendar numbers (Sunday 1 to Saturday 7); empty means a one-off alarm. */
    fun alarm(hour: Int, minute: Int, label: String? = null, days: List<Int> = emptyList()): String = clockIntent(
        Intent(android.provider.AlarmClock.ACTION_SET_ALARM).putExtra(android.provider.AlarmClock.EXTRA_HOUR, hour).putExtra(android.provider.AlarmClock.EXTRA_MINUTES, minute)
            .apply {
                if (!label.isNullOrBlank()) putExtra(android.provider.AlarmClock.EXTRA_MESSAGE, label)
                if (days.isNotEmpty()) putIntegerArrayListExtra(android.provider.AlarmClock.EXTRA_DAYS, ArrayList(days))
            },
        "Alarm set for ${spokenTime(hour, minute)} in your Clock app.",
    )

    /** Opens a web address in the phone's browser. Only http and https; anything else is refused. */
    fun openUrl(url: String): String {
        if (!isWebUrl(url)) return "Only http and https links can be opened."
        return launchIntent(Intent(Intent.ACTION_VIEW, android.net.Uri.parse(url.trim())), url.trim().take(80))
    }

    private var isTorchOn = false

    fun flashlight(on: Boolean? = null): String = try {
        val cm = context.getSystemService(Context.CAMERA_SERVICE) as CameraManager
        val id = cm.cameraIdList.firstOrNull { cm.getCameraCharacteristics(it).get(android.hardware.camera2.CameraCharacteristics.FLASH_INFO_AVAILABLE) == true }
        if (id == null) {
            "This phone has no flashlight."
        } else {
            val target = on ?: !isTorchOn
            cm.setTorchMode(id, target)
            isTorchOn = target
            if (target) "Flashlight on." else "Flashlight off."
        }
    } catch (e: Exception) {
        "I could not use the flashlight."
    }

    fun volume(up: Boolean): String {
        val am = context.getSystemService(Context.AUDIO_SERVICE) as AudioManager
        repeat(3) { am.adjustStreamVolume(AudioManager.STREAM_MUSIC, if (up) AudioManager.ADJUST_RAISE else AudioManager.ADJUST_LOWER, 0) }
        return if (up) "Louder." else "Quieter."
    }

    fun mute(mute: Boolean): String = try {
        val am = context.getSystemService(Context.AUDIO_SERVICE) as AudioManager
        val op = if (mute) AudioManager.ADJUST_MUTE else AudioManager.ADJUST_UNMUTE
        am.adjustStreamVolume(AudioManager.STREAM_MUSIC, op, 0)
        am.adjustStreamVolume(AudioManager.STREAM_RING, op, 0)
        am.adjustStreamVolume(AudioManager.STREAM_NOTIFICATION, op, 0)
        if (mute) "Muted." else "Unmuted."
    } catch (e: Exception) {
        "Could not adjust volume."
    }

    fun battery(): String = try {
        val ifilter = android.content.IntentFilter(Intent.ACTION_BATTERY_CHANGED)
        val batteryStatus: Intent? = context.registerReceiver(null, ifilter)
        val level = batteryStatus?.getIntExtra(android.os.BatteryManager.EXTRA_LEVEL, -1) ?: -1
        val scale = batteryStatus?.getIntExtra(android.os.BatteryManager.EXTRA_SCALE, -1) ?: -1
        val pct = if (level >= 0 && scale > 0) (level * 100 / scale) else -1
        val status = batteryStatus?.getIntExtra(android.os.BatteryManager.EXTRA_STATUS, -1) ?: -1
        val isCharging = status == android.os.BatteryManager.BATTERY_STATUS_CHARGING || status == android.os.BatteryManager.BATTERY_STATUS_FULL
        if (pct >= 0) {
            "Battery is at $pct percent${if (isCharging) " and charging" else ""}."
        } else {
            "Could not read battery level."
        }
    } catch (e: Exception) {
        "Could not read battery."
    }

    fun time(): String {
        val c = Calendar.getInstance()
        return "It is ${spokenTime(c.get(Calendar.HOUR_OF_DAY), c.get(Calendar.MINUTE))}."
    }

    fun date(): String {
        val sdf = java.text.SimpleDateFormat("EEEE, MMMM d", java.util.Locale.getDefault())
        return "Today is ${sdf.format(java.util.Date())}."
    }

    fun openCamera(): String = try {
        val intent = Intent(android.provider.MediaStore.INTENT_ACTION_STILL_IMAGE_CAMERA).addFlags(Intent.FLAG_ACTIVITY_NEW_TASK)
        context.startActivity(intent)
        "Opening camera."
    } catch (e: Exception) {
        openApp("camera")
    }

    fun mediaNext(): String {
        dispatchMediaKey(android.view.KeyEvent.KEYCODE_MEDIA_NEXT)
        return "Skipping to next song."
    }

    fun spotifyPlay(query: String): String {
        if (query.isBlank()) return "Tell me which song to play on Spotify."
        val search = Intent(android.provider.MediaStore.INTENT_ACTION_MEDIA_PLAY_FROM_SEARCH)
            .putExtra(android.app.SearchManager.QUERY, query)
            .putExtra(android.provider.MediaStore.EXTRA_MEDIA_FOCUS, "vnd.android.cursor.item/audio")
            .addFlags(Intent.FLAG_ACTIVITY_NEW_TASK)
        val spotifySearch = Intent(Intent.ACTION_VIEW, Uri.parse("spotify:search:${Uri.encode(query)}"))
            .setPackage("com.spotify.music")
            .addFlags(Intent.FLAG_ACTIVITY_NEW_TASK)
        return try {
            // Some Spotify versions reject a package-bound media-search intent; retry
            // through Android's resolver before falling back to Spotify's search URI.
            val packageSearch = Intent(search).setPackage("com.spotify.music")
            try {
                context.startActivity(packageSearch)
            } catch (_: android.content.ActivityNotFoundException) {
                try {
                    context.startActivity(search)
                } catch (_: android.content.ActivityNotFoundException) {
                    context.startActivity(spotifySearch)
                }
            }
            "Asked Spotify to play $query. Playback has not been confirmed."
        } catch (_: android.content.ActivityNotFoundException) {
            "Spotify could not accept a song request on this phone. Open Spotify and search for $query."
        } catch (_: SecurityException) {
            "Android blocked the Spotify song request. Open Spotify and try again."
        }
    }

    fun mediaPrevious(): String {
        dispatchMediaKey(android.view.KeyEvent.KEYCODE_MEDIA_PREVIOUS)
        return "Previous song."
    }

    fun mediaPlay(): String {
        dispatchMediaKey(android.view.KeyEvent.KEYCODE_MEDIA_PLAY)
        return "Playing music."
    }

    fun mediaPause(): String {
        dispatchMediaKey(android.view.KeyEvent.KEYCODE_MEDIA_PAUSE)
        return "Paused music."
    }

    fun mediaPlayPause(): String {
        dispatchMediaKey(android.view.KeyEvent.KEYCODE_MEDIA_PLAY_PAUSE)
        return "Toggled playback."
    }

    private fun dispatchMediaKey(keyCode: Int) {
        val am = context.getSystemService(Context.AUDIO_SERVICE) as AudioManager
        am.dispatchMediaKeyEvent(android.view.KeyEvent(android.view.KeyEvent.ACTION_DOWN, keyCode))
        am.dispatchMediaKeyEvent(android.view.KeyEvent(android.view.KeyEvent.ACTION_UP, keyCode))
    }

    fun openApp(name: String): String {
        val target = name.trim().lowercase(java.util.Locale.ROOT)
        // Common system settings shortcuts
        when (target) {
            "settings" -> return launchIntent(Intent(android.provider.Settings.ACTION_SETTINGS), "Settings")
            "wifi", "wi-fi", "wifi settings" -> return launchIntent(Intent(android.provider.Settings.ACTION_WIFI_SETTINGS), "Wi-Fi settings")
            "bluetooth", "bluetooth settings" -> return launchIntent(Intent(android.provider.Settings.ACTION_BLUETOOTH_SETTINGS), "Bluetooth settings")
            "display", "display settings" -> return launchIntent(Intent(android.provider.Settings.ACTION_DISPLAY_SETTINGS), "Display settings")
            "sound", "sounds", "sound settings" -> return launchIntent(Intent(android.provider.Settings.ACTION_SOUND_SETTINGS), "Sound settings")
            "camera" -> return openCamera()
        }

        val pm = context.packageManager
        val launcher = Intent(Intent.ACTION_MAIN).addCategory(Intent.CATEGORY_LAUNCHER)
        val apps = pm.queryIntentActivities(launcher, 0).map { it.loadLabel(pm).toString() to it.activityInfo.packageName }

        // Find exact, prefix, substring, or package name match
        val hit = apps.firstOrNull { it.first.equals(target, true) }
            ?: apps.firstOrNull { it.first.contains(target, true) }
            ?: apps.firstOrNull { it.second.contains(target, true) }
            ?: apps.filter { it.first.contains(target, true) }.minByOrNull { it.first.length }
            ?: return "I could not find an app called $name."

        return try {
            val intent = pm.getLaunchIntentForPackage(hit.second)!!.addFlags(Intent.FLAG_ACTIVITY_NEW_TASK or Intent.FLAG_ACTIVITY_RESET_TASK_IF_NEEDED)
            context.startActivity(intent)
            "Opening ${hit.first}."
        } catch (e: Exception) {
            "Android does not let me open apps while the screen is off. Open the Griffin app first, or allow display over other apps."
        }
    }

    /** Opens the WhatsApp chat for a contact number (10-digit Indian numbers get +91). Opens only; never sends. */
    fun openWhatsAppChat(number: String, name: String): String {
        val digits = number.filter { it.isDigit() }.let { if (it.length == 10) "91$it" else it.trimStart('0') }
        if (digits.length < 8) return "I could not use the number saved for $name."
        return try {
            val intent = Intent(Intent.ACTION_VIEW, android.net.Uri.parse("https://wa.me/$digits")).setPackage("com.whatsapp").addFlags(Intent.FLAG_ACTIVITY_NEW_TASK)
            context.startActivity(intent)
            "Opening your WhatsApp chat with $name."
        } catch (e: Exception) {
            "I could not open WhatsApp for $name. Is it installed, and is the screen on?"
        }
    }

    private fun launchIntent(intent: Intent, label: String): String = try {
        context.startActivity(intent.addFlags(Intent.FLAG_ACTIVITY_NEW_TASK))
        "Opening $label."
    } catch (e: Exception) {
        "Could not open $label."
    }

    fun openRingtoneSettings(): String = try {
        val intent = Intent(android.media.RingtoneManager.ACTION_RINGTONE_PICKER).apply {
            putExtra(android.media.RingtoneManager.EXTRA_RINGTONE_TYPE, android.media.RingtoneManager.TYPE_RINGTONE)
            putExtra(android.media.RingtoneManager.EXTRA_RINGTONE_SHOW_DEFAULT, true)
            putExtra(android.media.RingtoneManager.EXTRA_RINGTONE_SHOW_SILENT, true)
            addFlags(Intent.FLAG_ACTIVITY_NEW_TASK)
        }
        context.startActivity(intent)
        "Opening ringtone selector."
    } catch (e: Exception) {
        launchIntent(Intent(android.provider.Settings.ACTION_SOUND_SETTINGS), "Sound and ringtone settings")
    }

    fun openWallpaperSettings(): String = try {
        val intent = Intent(Intent.ACTION_SET_WALLPAPER).addFlags(Intent.FLAG_ACTIVITY_NEW_TASK)
        context.startActivity(intent)
        "Opening wallpaper settings."
    } catch (e: Exception) {
        launchIntent(Intent(android.provider.Settings.ACTION_DISPLAY_SETTINGS), "Display and wallpaper settings")
    }

    fun openDeveloperOptions(): String = try {
        val intent = Intent(android.provider.Settings.ACTION_APPLICATION_DEVELOPMENT_SETTINGS).addFlags(Intent.FLAG_ACTIVITY_NEW_TASK)
        context.startActivity(intent)
        "Opening Developer Options."
    } catch (e: Exception) {
        "Could not open Developer Options. You may need to enable developer mode in About Phone first."
    }

    fun searchWeb(query: String): String = try {
        val escaped = java.net.URLEncoder.encode(query.trim(), "UTF-8")
        val intent = Intent(Intent.ACTION_VIEW, Uri.parse("https://www.google.com/search?q=$escaped")).addFlags(Intent.FLAG_ACTIVITY_NEW_TASK)
        context.startActivity(intent)
        "Searching for $query."
    } catch (e: Exception) {
        "Could not open browser."
    }

    companion object {
        fun isWebUrl(url: String): Boolean {
            val u = url.trim()
            return (u.startsWith("http://", true) || u.startsWith("https://", true)) && u.length > 10 && u.none { it.isWhitespace() }
        }

        fun spokenDuration(seconds: Int): String {
            val h = seconds / 3600
            val m = seconds % 3600 / 60
            val s = seconds % 60
            val parts = buildList {
                if (h > 0) add("$h ${if (h == 1) "hour" else "hours"}")
                if (m > 0) add("$m ${if (m == 1) "minute" else "minutes"}")
                if (s > 0) add("$s ${if (s == 1) "second" else "seconds"}")
            }
            return parts.joinToString(" ")
        }

        fun spokenTime(hour: Int, minute: Int): String {
            val h12 = if (hour % 12 == 0) 12 else hour % 12
            val mer = if (hour < 12) "AM" else "PM"
            return if (minute == 0) "$h12 $mer" else "$h12:${minute.toString().padStart(2, '0')} $mer"
        }
    }
}
