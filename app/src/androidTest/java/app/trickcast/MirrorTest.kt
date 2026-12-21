package app.trickcast

import android.content.Intent
import android.os.Environment
import androidx.test.platform.app.InstrumentationRegistry
import androidx.test.uiautomator.By
import androidx.test.uiautomator.UiDevice
import androidx.test.uiautomator.UiObject2
import androidx.test.uiautomator.Until
import org.junit.Assert.assertNotNull
import org.junit.Assert.assertTrue
import org.junit.Before
import org.junit.Test
import java.io.File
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
        phone.takeScreenshot(File(context.getExternalFilesDir(Environment.DIRECTORY_PICTURES), "$name.png"))
    }

    private fun find(text: String, seconds: Int = 20): UiObject2 {
        val found = phone.wait(Until.findObject(By.text(Pattern.compile(text))), seconds * 1000L)
        if (found == null) picture("missing-${text.filter { it.isLetter() }}")
        assertNotNull("\"$text\" did not appear", found)
        return found
    }

    private fun allowSharing() {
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
        find("Stop").click()
        assertTrue(phone.wait(Until.gone(By.text("Your screen is on")), 8000))
    }

    @Test
    fun showsAnAddressForBrowsers() {
        find("Any web browser").click()
        allowSharing()
        find("Then type this code", 30)
        Thread.sleep(3000)
        picture("5-browser")
        find("Stop").click()
    }
}
