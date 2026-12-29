package app.trickcast

import android.content.Intent
import androidx.test.platform.app.InstrumentationRegistry
import androidx.test.uiautomator.By
import androidx.test.uiautomator.UiDevice
import androidx.test.uiautomator.UiObject2
import androidx.test.uiautomator.Until
import org.junit.Assert.assertNotNull
import org.junit.Assert.assertTrue
import org.junit.Before
import org.junit.Test
import java.io.DataInputStream
import java.net.HttpURLConnection
import java.net.Socket
import java.net.URL
import java.util.regex.Pattern

/** Mirrors the emulator's screen for real, to a simulated AirPlay TV on the host (10.0.2.2:7000, PIN 1234). */
class MirrorTest {
    private val instrumentation = InstrumentationRegistry.getInstrumentation()
    private val phone = UiDevice.getInstance(instrumentation)
    private val context = instrumentation.targetContext

    @Before
    fun open() {
        phone.executeShellCommand("pm grant app.trickcast android.permission.RECORD_AUDIO")
        phone.executeShellCommand("pm grant app.trickcast android.permission.POST_NOTIFICATIONS")
        context.startActivity(context.packageManager.getLaunchIntentForPackage("app.trickcast")!!
            .addFlags(Intent.FLAG_ACTIVITY_NEW_TASK or Intent.FLAG_ACTIVITY_CLEAR_TASK))
        find("Screens nearby")
        picture("1-home")
    }

    private fun picture(name: String) {
        phone.waitForIdle(2000)
        phone.executeShellCommand("mkdir -p /sdcard/shots") // outlives the app, which is uninstalled afterwards
        phone.executeShellCommand("screencap -p /sdcard/shots/$name.png")
    }

    private fun find(text: String, seconds: Int = 20): UiObject2 {
        val found = phone.wait(Until.findObject(By.text(Pattern.compile(text))), seconds * 1000L)
        if (found == null) picture("missing-${text.filter { it.isLetter() }}")
        assertNotNull("\"$text\" did not appear", found)
        return found
    }

    private fun allowSharing() {
        // Android 14 asks "one app or everything", and starts at one app.
        phone.wait(Until.findObject(By.text(Pattern.compile("(?i)(share )?(a single|one) app"))), 4000)?.let {
            picture("choice-${System.currentTimeMillis() % 100000}")
            it.click()
            find("(?i)(share )?entire screen").click()
        }
        find("(?i)(start|start now|share screen|share entire screen|next)").click()
    }

    @Test
    fun mirrorsToAnAirPlayTv() {
        find("Add by IP address").click()
        find("AirPlay").click()
        phone.wait(Until.findObject(By.clazz("android.widget.EditText")), 5000).text = "10.0.2.2:7000"
        find("Continue").click()
        find("Mirror my screen")
        picture("2-device")
        find("Mirror my screen").click()
        allowSharing()
        find("Type the code on.*")
        picture("3-code")
        phone.wait(Until.findObject(By.clazz("android.widget.EditText")), 5000).text = "1234"
        find("Connect").click()
        find("Your screen is on", 30)
        Thread.sleep(8000)
        picture("4-live")
        assertTrue("it stopped by itself", Live.state.value.phase == Phase.LIVE)
        assertTrue("no sound was sent: ${Live.state.value.note}", Live.state.value.sound)
        find("Stop").click()
        assertTrue(phone.wait(Until.gone(By.text("Your screen is on")), 8000))

        // Again and again, now without a code.
        repeat(6) { round ->
            context.startActivity(context.packageManager.getLaunchIntentForPackage("app.trickcast")!!.addFlags(Intent.FLAG_ACTIVITY_NEW_TASK))
            find("Add by IP address").click()
            find("AirPlay").click()
            phone.wait(Until.findObject(By.clazz("android.widget.EditText")), 5000).text = "10.0.2.2:7000"
            find("Continue").click()
            find("Mirror my screen").click()
            allowSharing()
            find("Your screen is on", 30)
            Thread.sleep(4000)
            assertTrue("no sound in round $round: ${Live.state.value.note}", Live.state.value.sound)
            find("Stop").click()
            assertTrue(phone.wait(Until.gone(By.text("Your screen is on")), 8000))
        }
    }

    @Test
    fun showsAnAddressForBrowsers() {
        find("Any web browser").click()
        allowSharing()
        find("Then type this code", 30)
        Thread.sleep(3000)
        picture("5-browser")
        Thread.sleep(5000) // a still screen, so nothing new is being drawn
        assertTrue("a browser joining a still screen got no picture", joinAsBrowser() > 0)
        find("Stop").click()
    }

    /** Watches for up to 8 seconds as a browser does; returns the bytes of picture received. */
    private fun joinAsBrowser(): Int {
        val state = Live.state.value
        val port = state.address.substringAfterLast(':').toInt()
        val ask = URL("http://127.0.0.1:$port/code").openConnection() as HttpURLConnection
        ask.doOutput = true
        ask.outputStream.use { it.write(state.browserCode.toByteArray()) }
        val token = ask.inputStream.bufferedReader().readText()
        Socket("127.0.0.1", port).use { socket ->
            socket.soTimeout = 8000
            socket.getOutputStream().write(("GET /live?t=$token HTTP/1.1\r\nHost: x\r\nUpgrade: websocket\r\nConnection: Upgrade\r\n" +
                "Sec-WebSocket-Key: dGhlIHNhbXBsZSBub25jZQ==\r\nSec-WebSocket-Version: 13\r\n\r\n").toByteArray())
            val input = DataInputStream(socket.getInputStream().buffered())
            @Suppress("DEPRECATION")
            while (!input.readLine().isNullOrEmpty()) Unit
            var picture = 0
            // The format, then the header, then the first frame.
            repeat(3) {
                val text = input.readUnsignedByte() == 0x81
                val size = when (val n = input.readUnsignedByte()) { 126 -> input.readUnsignedShort(); 127 -> input.readLong().toInt(); else -> n }
                input.readFully(ByteArray(size))
                if (!text) picture += size
            }
            return picture
        }
    }
}
