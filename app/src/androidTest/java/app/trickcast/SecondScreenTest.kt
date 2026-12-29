package app.trickcast

import android.content.Intent
import android.graphics.Bitmap
import androidx.test.platform.app.InstrumentationRegistry
import androidx.test.uiautomator.By
import androidx.test.uiautomator.UiDevice
import androidx.test.uiautomator.UiObject2
import androidx.test.uiautomator.Until
import org.junit.Assert.assertEquals
import org.junit.Assert.assertNotNull
import org.junit.Assert.assertTrue
import org.junit.Test
import java.net.ServerSocket
import java.util.concurrent.CountDownLatch
import java.util.concurrent.TimeUnit
import java.util.regex.Pattern
import kotlin.concurrent.thread

/** Uses the simulated AirPlay TV as a second screen, and the phone for something else meanwhile. */
class SecondScreenTest {
    private val instrumentation = InstrumentationRegistry.getInstrumentation()
    private val phone = UiDevice.getInstance(instrumentation)
    private val context = instrumentation.targetContext

    private fun picture(name: String) {
        phone.executeShellCommand("mkdir -p /sdcard/shots")
        phone.executeShellCommand("screencap -p /sdcard/shots/$name.png")
    }

    private fun find(text: String, seconds: Int = 20): UiObject2 {
        val found = phone.wait(Until.findObject(By.text(Pattern.compile(text))), seconds * 1000L)
        if (found == null) picture("missing-${text.filter { it.isLetter() }}")
        assertNotNull("\"$text\" did not appear", found)
        return found
    }

    private fun ask(script: String): String {
        var answer = ""
        val done = CountDownLatch(1)
        instrumentation.runOnMainSync { SecondScreen.current.value!!.web.evaluateJavascript(script) { answer = it; done.countDown() } }
        assertTrue("the page did not answer", done.await(10, TimeUnit.SECONDS))
        return answer.trim('"')
    }

    private fun until(what: String, seconds: Int = 15, isSo: () -> Boolean) {
        repeat(seconds * 4) { if (isSo()) return; Thread.sleep(250) }
        picture("late-${what.filter { it.isLetter() }}")
        throw AssertionError("not so in time: $what")
    }

    /** The colour in the middle of what the TV is sent. */
    private fun middle(): Int {
        val picture = Bitmap.createBitmap(320, 180, Bitmap.Config.ARGB_8888)
        val done = CountDownLatch(1)
        instrumentation.runOnMainSync { SecondScreen.current.value!!.copyTo(picture) { done.countDown() } }
        done.await(5, TimeUnit.SECONDS)
        return picture.getPixel(160, 90) and 0xFFFFFF
    }

    @Test
    fun showsItsOwnPageWhileThePhoneIsUsed() {
        phone.executeShellCommand("pm grant app.trickcast android.permission.RECORD_AUDIO")
        phone.executeShellCommand("pm grant app.trickcast android.permission.POST_NOTIFICATIONS")
        val page = """<!doctype html><meta name=viewport content="width=device-width"><body style="margin:0;height:3000px;background:#0000ff;font:30px sans-serif;color:#fff">
            <form onsubmit="window.sent=q.value;return false"><input id=q style="width:100%;height:100px;font-size:40px"></form>
            <div onclick="document.body.style.background='#ff0000';window.taps=(window.taps||0)+1" style="height:800px">Second screen</div>
            <script>let n=0;(function f(){n++;requestAnimationFrame(f)})();const a=new AudioContext(),o=a.createOscillator();o.connect(a.destination);o.start()</script>"""
        ServerSocket(0).use { server ->
            thread(isDaemon = true) {
                while (true) {
                    val socket = runCatching { server.accept() }.getOrNull() ?: break
                    runCatching {
                        socket.use {
                            val lines = it.getInputStream().bufferedReader()
                            while (!lines.readLine().isNullOrEmpty()) Unit
                            it.getOutputStream().write("HTTP/1.1 200 OK\r\nContent-Type: text/html\r\nContent-Length: ${page.length}\r\nConnection: close\r\n\r\n$page".toByteArray())
                        }
                    }
                }
            }
            SecondScreen.address.value = "http://127.0.0.1:${server.localPort}/"
            context.startActivity(context.packageManager.getLaunchIntentForPackage("app.trickcast")!!
                .addFlags(Intent.FLAG_ACTIVITY_NEW_TASK or Intent.FLAG_ACTIVITY_CLEAR_TASK))
            find("Add by IP address").click()
            find("AirPlay").click()
            phone.wait(Until.findObject(By.clazz("android.widget.EditText")), 5000).text = "10.0.2.2:7000"
            find("Continue").click()
            find("Use as a second screen")
            picture("a1-choose")
            find("Use as a second screen").click()
            phone.wait(Until.findObject(By.text(Pattern.compile("(?i)(share )?(a single|one) app"))), 5000)?.let {
                it.click()
                find("(?i)(share )?entire screen").click()
            }
            find("(?i)(start|start now|share screen|next)").click()
            // Asks for the TV's code only if no test before this one has paired.
            until("connected", 40) {
                if (phone.hasObject(By.text(Pattern.compile("Type the code on.*")))) {
                    phone.findObject(By.clazz("android.widget.EditText"))?.text = "1234"
                    phone.findObject(By.text("Connect"))?.click()
                    Thread.sleep(1500)
                }
                Live.state.value.phase == Phase.LIVE && SecondScreen.current.value != null
            }
            find("Type on the TV")
            until("the page is on the TV") { middle() == 0x0000FF }
            Thread.sleep(1000)
            picture("a2-controls")

            // Touches on the phone's small picture reach the page.
            val small = phone.wait(Until.findObject(By.descStartsWith("What the TV shows")), 5000)
            assertNotNull("no picture of the TV", small)
            val box = small.visibleBounds
            phone.click(box.centerX(), box.centerY())
            until("a tap reached the page") { ask("window.taps||0") == "1" && middle() == 0xFF0000 }
            phone.swipe(box.centerX(), box.bottom - 20, box.centerX(), box.top + 20, 20)
            until("the page scrolled") { ask("Math.round(scrollY)").toDouble() > 50 }
            ask("scrollTo(0,0)")
            Thread.sleep(500)
            phone.click(box.centerX(), box.top + box.height() / 20)
            until("the box is chosen") { ask("document.activeElement.id") == "q" }
            phone.findObjects(By.clazz("android.widget.EditText")).last().text = "h\u00e9llo"
            until("typing reached the page") { ask("q.value") == "h\u00e9llo" }
            instrumentation.runOnMainSync { SecondScreen.current.value!!.enter() }
            until("enter reached the page") { ask("window.sent") == "h\u00e9llo" }

            // The phone does something else; the page keeps moving and is still sent.
            context.startActivity(Intent(android.provider.Settings.ACTION_SETTINGS).addFlags(Intent.FLAG_ACTIVITY_NEW_TASK))
            assertTrue(phone.wait(Until.gone(By.text("Type on the TV")), 5000))
            Thread.sleep(3000)
            val before = ask("n").toInt()
            Thread.sleep(6000)
            val drawn = ask("n").toInt() - before
            picture("a3-phone-free")
            assertTrue("the page nearly stopped: $drawn frames in 6 seconds", drawn > 30)
            assertEquals(0xFF0000, middle())
            assertEquals(Phase.LIVE, Live.state.value.phase)
            assertTrue("no sound was sent: ${Live.state.value.note}", Live.state.value.sound)

            // Only to be looked at: the real site, which may change or be out of reach.
            instrumentation.runOnMainSync { SecondScreen.current.value!!.open("youtube.com/results?search_query=big+buck+bunny") }
            context.startActivity(context.packageManager.getLaunchIntentForPackage("app.trickcast")!!.addFlags(Intent.FLAG_ACTIVITY_NEW_TASK))
            Thread.sleep(20000)
            picture("a4-youtube")
            instrumentation.runOnMainSync { SecondScreen.current.value!!.open("youtube.com/watch?v=aqz-KE-bpKQ") }
            Thread.sleep(25000)
            picture("a5-video")
            CastService.stop(context)
            until("it stopped") { Live.state.value.phase == Phase.IDLE && SecondScreen.current.value == null }
            assertEquals("", Live.state.value.error)
        }
    }
}
