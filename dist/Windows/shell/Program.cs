using System;
using System.IO;
using System.Reflection;
using System.Runtime.InteropServices;
using System.Security.AccessControl;
using System.Security.Principal;
using System.Threading;
using System.Windows.Forms;
using Microsoft.Win32;

namespace MiniBrowser;

internal static class Program
{
    [STAThread]
    private static void Main(string[] args)
    {
        try
        {
            var shell = ShellHost.Detect();

            // 单实例：同一份安装已有实例在跑时，唤出它的窗口后直接退出
            Mutex? single = null;
            if (shell is not null)
            {
                single = new Mutex(true, shell.SingleInstanceMutex, out var firstInstance);
                if (!firstInstance)
                {
                    SingleInstance.PostMessage(SingleInstance.HwndBroadcast,
                        SingleInstance.ShowMessage, IntPtr.Zero, IntPtr.Zero);
                    return;
                }
            }

#if NETFRAMEWORK
            BootstrapSingleFile();
            if (shell is null) RegisterInWindows();
            Application.EnableVisualStyles();
            Application.SetCompatibleTextRenderingDefault(false);
#else
            ApplicationConfiguration.Initialize();
#endif
            Application.Run(shell is not null
                ? new Form1(null, shell)
                : new Form1(args.Length > 0 ? args[0] : null));
            GC.KeepAlive(single);
        }
        catch (Exception ex)
        {
            MessageBox.Show("启动失败：\r\n" + ex, "MiniBrowser",
                MessageBoxButtons.OK, MessageBoxIcon.Error);
        }
    }

#if NETFRAMEWORK
    /// <summary>
    /// 把 MiniBrowser 注册为 Windows 认可的浏览器（HKCU，无需管理员权限）：
    /// 出现在“设置-默认应用-Web 浏览器”列表中，可被选为默认浏览器；
    /// 同时注册 App Paths，Win+R 输入 minibrowser 即可启动。
    /// 每次启动都会刷新注册，exe 移动位置后路径自动更新。
    /// </summary>
    private static void RegisterInWindows()
    {
        try
        {
            var exe = Assembly.GetExecutingAssembly().Location;

            using (var root = Registry.CurrentUser.CreateSubKey(@"Software\Clients\StartMenuInternet\MiniBrowser"))
            {
                root.SetValue(null, "MiniBrowser");
                root.SetValue("DefaultIcon", "\"" + exe + "\",0");
                using (var cmd = root.CreateSubKey(@"shell\open\command"))
                    cmd.SetValue(null, "\"" + exe + "\" \"%1\"");
                using (var cap = root.CreateSubKey("Capabilities"))
                {
                    cap.SetValue("ApplicationName", "MiniBrowser");
                    cap.SetValue("ApplicationIcon", "\"" + exe + "\",0");
                    using (var sm = cap.CreateSubKey("StartMenu"))
                        sm.SetValue("StartMenuInternet", "MiniBrowser");
                    using (var ua = cap.CreateSubKey("URLAssociations"))
                    {
                        ua.SetValue("http", "MiniBrowserHTML");
                        ua.SetValue("https", "MiniBrowserHTML");
                    }
                }
            }

            using (var ra = Registry.CurrentUser.CreateSubKey(@"Software\RegisteredApplications"))
                ra.SetValue("MiniBrowser", @"Software\Clients\StartMenuInternet\MiniBrowser\Capabilities");

            using (var prog = Registry.CurrentUser.CreateSubKey(@"Software\Classes\MiniBrowserHTML"))
            {
                prog.SetValue(null, "MiniBrowser HTML 文档");
                using (var icon = prog.CreateSubKey("DefaultIcon"))
                    icon.SetValue(null, "\"" + exe + "\",0");
                using (var cmd = prog.CreateSubKey(@"shell\open\command"))
                    cmd.SetValue(null, "\"" + exe + "\" \"%1\"");
            }

            using (var ap = Registry.CurrentUser.CreateSubKey(
                @"Software\Microsoft\Windows\CurrentVersion\App Paths\MiniBrowser.exe"))
            {
                ap.SetValue(null, exe);
            }
        }
        catch
        {
            // 注册失败不影响浏览器本身的使用
        }
    }

    /// <summary>
    /// 单文件模式：从内嵌资源中加载 WebView2 托管程序集，
    /// 并把原生 WebView2Loader.dll 解压到临时目录预加载，
    /// 因此整个程序只需要这一个 exe，无需任何附带文件。
    /// </summary>
    private static void BootstrapSingleFile()
    {
        var asm = Assembly.GetExecutingAssembly();

        AppDomain.CurrentDomain.AssemblyResolve += (s, e) =>
        {
            var name = new AssemblyName(e.Name).Name;
            using var st = asm.GetManifestResourceStream("MiniBrowser.Lib." + name + ".dll");
            if (st is null) return null;
            using var ms = new MemoryStream();
            st.CopyTo(ms);
            return Assembly.Load(ms.ToArray());
        };

        // 解压到**当前用户私有目录**，而不是 %TEMP%\MiniBrowser：
        // %TEMP% 对同用户低完整性进程可写，攻击者可以预置一个恶意 WebView2Loader.dll，
        // 或者在文件被占用时利用「保留现有文件」的分支让程序加载它 —— 那是同用户代码执行。
        // LocalAppData 下带随机名的子目录 + 只给当前用户 ACL，别人写不进去。
        var dir = Path.Combine(
            Environment.GetFolderPath(Environment.SpecialFolder.LocalApplicationData),
            "ElainaChat", "webview2loader");
        Directory.CreateDirectory(dir);
        TryRestrictToCurrentUser(dir);
        var loaderPath = Path.Combine(dir, "WebView2Loader.dll");

        using (var st = asm.GetManifestResourceStream("MiniBrowser.Lib.WebView2Loader.dll"))
        using (var ms = new MemoryStream())
        {
            st!.CopyTo(ms);
            var expected = ms.ToArray();
            // 已存在且内容一致就复用（另一个实例正加载它时无法覆盖）；不一致则必须重写 ——
            // 绝不「保留现有文件直接用」：那正好是种植攻击想要的分支。
            if (!File.Exists(loaderPath) || !ContentMatches(loaderPath, expected))
            {
                var tmp = loaderPath + "." + Guid.NewGuid().ToString("N") + ".tmp";
                File.WriteAllBytes(tmp, expected);
                // .NET Framework 的 File.Move 没有 overwrite 重载：先删再移。
                // 删目标不是风险 —— 走到这里说明内容不一致，那个文件本来就可疑。
                try
                {
                    if (File.Exists(loaderPath)) File.Delete(loaderPath);
                    File.Move(tmp, loaderPath);
                }
                catch (IOException)
                {
                    // 被运行中的实例占用：放弃预加载，WebView2 会自己找它。
                    try { File.Delete(tmp); } catch (IOException) { }
                }
            }
        }
        // 限定搜索路径：只从系统目录与这个私有目录加载，不从当前工作目录 / PATH 找同名 DLL。
        LoadLibraryEx(loaderPath, IntPtr.Zero, LoadLibrarySearchDefaultDirs | LoadLibrarySearchSystem32);
    }

    private const uint LoadLibrarySearchDefaultDirs = 0x00001000;
    private const uint LoadLibrarySearchSystem32 = 0x00000800;

    private static bool ContentMatches(string path, byte[] expected)
    {
        try
        {
            var actual = File.ReadAllBytes(path);
            if (actual.Length != expected.Length) return false;
            for (var i = 0; i < actual.Length; i++)
            {
                if (actual[i] != expected[i]) return false;
            }
            return true;
        }
        catch { return false; }
    }

    /// <summary>把目录 ACL 收成「只有当前用户可读写」，挡住同机其它账户预置文件。</summary>
    private static void TryRestrictToCurrentUser(string dir)
    {
        try
        {
            var info = new DirectoryInfo(dir);
            var security = info.GetAccessControl();
            security.SetAccessRuleProtection(true, false);
            var user = WindowsIdentity.GetCurrent().User;
            if (user is not null)
            {
                security.AddAccessRule(new FileSystemAccessRule(
                    user, FileSystemRights.FullControl, InheritanceFlags.ContainerInherit | InheritanceFlags.ObjectInherit,
                    PropagationFlags.None, AccessControlType.Allow));
            }
            info.SetAccessControl(security);
        }
        catch { /* 无权限改 ACL 时不影响功能：路径本身已在用户私有目录下 */ }
    }

    [DllImport("kernel32.dll", SetLastError = true, CharSet = CharSet.Unicode)]
    private static extern IntPtr LoadLibraryEx(string fileName, IntPtr file, uint flags);
#endif
}

