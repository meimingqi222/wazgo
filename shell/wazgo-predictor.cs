using System;
using System.Collections.Generic;
using System.Diagnostics;
using System.IO;
using System.Text;
using System.Threading;
using System.Threading.Tasks;
using System.Management.Automation;
using System.Management.Automation.Language;
using System.Management.Automation.Subsystem;
using System.Management.Automation.Subsystem.Prediction;

namespace Wazgo.PowerShell
{
    public sealed class WazgoPredictor : ICommandPredictor
    {
        private static readonly Guid PredictorId = new Guid("5d1ed3f5-9ef3-47f1-930e-63a62efb596c");
        private const int MaxSuggestions = 8;
        private const int ResponseWaitMilliseconds = 120;
        private const int PredictWaitMilliseconds = 60;
        private static readonly object serverLock = new object();
        private static int busy;
        private static Process serverProcess;
        private static Task<string> pendingResponse;

        public Guid Id => PredictorId;
        public string Name => "wazgo";
        public string Description => "wazgo spec-driven completion and local command predictions";

        /// <summary>
        /// Exposes the persistent wazgo complete-server to PowerShell's Tab
        /// completer so Tab and popup filtering avoid per-key process spawns.
        /// Returns null when the persistent server is unavailable or busy so
        /// callers can transparently fall back to invoking `wazgo complete`.
        /// </summary>
        public static string Complete(string input, string cwd, int timeoutMs = 450)
        {
            if (input == null)
            {
                return string.Empty;
            }
            if (timeoutMs < 50)
            {
                timeoutMs = 50;
            }
            bool lockTaken = false;
            try
            {
                Monitor.TryEnter(serverLock, timeoutMs, ref lockTaken);
                if (!lockTaken)
                {
                    return null;
                }
                string frame = Convert.ToBase64String(Encoding.UTF8.GetBytes(cwd ?? string.Empty)) + "\t" +
                    Convert.ToBase64String(Encoding.UTF8.GetBytes(input)) + "\n";
                return SendFrameLocked(frame, timeoutMs, CancellationToken.None);
            }
            catch
            {
                return null;
            }
            finally
            {
                if (lockTaken)
                {
                    Monitor.Exit(serverLock);
                }
            }
        }

        public SuggestionPackage GetSuggestion(PredictionClient client, PredictionContext context, CancellationToken cancellationToken)
        {
            string input = context.InputAst.Extent.Text;
            if (string.IsNullOrWhiteSpace(input))
            {
                return default(SuggestionPackage);
            }

            // PSReadLine may call predictors for every keystroke. Skip
            // overlapping calls instead of queuing stale work.
            if (Interlocked.Exchange(ref busy, 1) != 0)
            {
                return default(SuggestionPackage);
            }

            try
            {
                return GetSuggestions(input, client, context, cancellationToken);
            }
            catch
            {
                return default(SuggestionPackage);
            }
            finally
            {
                Interlocked.Exchange(ref busy, 0);
            }
        }

        private static SuggestionPackage GetSuggestions(string input, PredictionClient client, PredictionContext context, CancellationToken cancellationToken)
        {
            string cwd = client.CurrentLocation == null ? string.Empty : client.CurrentLocation.Path;
            var suggestions = new List<PredictiveSuggestion>(MaxSuggestions);
            var seen = new HashSet<string>(StringComparer.OrdinalIgnoreCase);

            // 1. Fast local prediction (sequence / workflow / retry / cwd history)
            //    via the persistent server's reused SQLite connection.
            string session = Environment.GetEnvironmentVariable("WAZGO_SESSION_ID") ?? string.Empty;
            if (!cancellationToken.IsCancellationRequested)
            {
                string predOut = RunWazgoPredict(input, cwd, session, cancellationToken);
                if (!string.IsNullOrEmpty(predOut))
                {
                    using (var reader = new StringReader(predOut))
                    {
                        string predLine = reader.ReadLine();
                        if (!string.IsNullOrEmpty(predLine))
                        {
                            string[] parts = predLine.Split(new[] { '\t' }, 2);
                            string cmd = parts[0];
                            string tier = parts.Length >= 2 ? parts[1] : string.Empty;
                            if (!string.IsNullOrEmpty(cmd) &&
                                !string.Equals(cmd, input, StringComparison.Ordinal) &&
                                cmd.StartsWith(input, StringComparison.OrdinalIgnoreCase) &&
                                seen.Add(cmd))
                            {
                                suggestions.Add(new PredictiveSuggestion(cmd, FormatTierTooltip(tier)));
                            }
                        }
                    }
                }
            }

            // 2. Spec-driven + dynamic generator + filesystem completions.
            if (cancellationToken.IsCancellationRequested || suggestions.Count >= MaxSuggestions)
            {
                return suggestions.Count == 0 ? default(SuggestionPackage) : new SuggestionPackage(suggestions);
            }

            string output = RunWazgoComplete(input, cwd, cancellationToken);
            if (string.IsNullOrEmpty(output) || cancellationToken.IsCancellationRequested)
            {
                return suggestions.Count == 0 ? default(SuggestionPackage) : new SuggestionPackage(suggestions);
            }

            int replacementStart = GetReplacementStart(input, context);
            string typedPrefix = input.Substring(replacementStart);
            string head = input.Substring(0, replacementStart);

            using (var reader = new StringReader(output))
            {
                string line;
                while ((line = reader.ReadLine()) != null)
                {
                    if (cancellationToken.IsCancellationRequested || suggestions.Count >= MaxSuggestions)
                    {
                        break;
                    }

                    string[] parts = line.Split(new[] { '\t' }, 3);
                    if (parts.Length == 0 || parts[0].Length == 0)
                    {
                        continue;
                    }

                    // Predictive IntelliSense is inline/auto-presented, so fuzzy
                    // subsequence matches feel like incorrect full commands there.
                    // Keep automatic suggestions prefix-accurate; the richer Tab
                    // popup can still use wazgo's broader fuzzy matching.
                    string unquotedPrefix = typedPrefix;
                    if (unquotedPrefix.StartsWith("'", StringComparison.Ordinal) || unquotedPrefix.StartsWith("\"", StringComparison.Ordinal))
                    {
                        unquotedPrefix = unquotedPrefix.Substring(1);
                    }
                    if (unquotedPrefix.Length > 0 && !parts[0].StartsWith(unquotedPrefix, StringComparison.OrdinalIgnoreCase))
                    {
                        continue;
                    }

                    string completion = QuoteCompletion(parts[0], typedPrefix);
                    string suggestion = head + completion;
                    if (string.Equals(input, suggestion, StringComparison.Ordinal) || !seen.Add(suggestion))
                    {
                        continue;
                    }

                    string tooltip = parts.Length >= 3 && !string.IsNullOrWhiteSpace(parts[2]) && parts[2] != parts[0]
                        ? parts[2].Replace('\r', ' ').Replace('\n', ' ')
                        : null;
                    if (tooltip == null && parts.Length >= 2 && parts[1].Length > 0 && parts[1] != "argument")
                    {
                        tooltip = parts[1];
                    }

                    suggestions.Add(new PredictiveSuggestion(suggestion, tooltip));
                }
            }

            return suggestions.Count == 0 ? default(SuggestionPackage) : new SuggestionPackage(suggestions);
        }

        private static string FormatTierTooltip(string tier)
        {
            switch (tier)
            {
                case "sequence":
                    return "next in sequence";
                case "workflow":
                    return "workflow";
                case "retry":
                    return "retry failed command";
                case "cwd_history":
                    return "recent in directory";
                case "global_history":
                    return "recent command";
                case "completer":
                    return "completion";
                default:
                    return "predicted";
            }
        }

        private static string RunWazgoPredict(string prefix, string cwd, string session, CancellationToken cancellationToken)
        {
            bool lockTaken = false;
            try
            {
                Monitor.TryEnter(serverLock, 25, ref lockTaken);
                if (!lockTaken)
                {
                    return string.Empty;
                }
                string frame = "predict\t" +
                    Convert.ToBase64String(Encoding.UTF8.GetBytes(cwd ?? string.Empty)) + "\t" +
                    Convert.ToBase64String(Encoding.UTF8.GetBytes(session ?? string.Empty)) + "\t" +
                    Convert.ToBase64String(Encoding.UTF8.GetBytes(prefix ?? string.Empty)) + "\n";
                return SendFrameLocked(frame, PredictWaitMilliseconds, cancellationToken) ?? string.Empty;
            }
            catch
            {
                return string.Empty;
            }
            finally
            {
                if (lockTaken)
                {
                    Monitor.Exit(serverLock);
                }
            }
        }

        private static string RunWazgoComplete(string input, string cwd, CancellationToken cancellationToken)
        {
            bool lockTaken = false;
            try
            {
                Monitor.TryEnter(serverLock, 30, ref lockTaken);
                if (!lockTaken)
                {
                    return string.Empty;
                }
                string frame = Convert.ToBase64String(Encoding.UTF8.GetBytes(cwd ?? string.Empty)) + "\t" +
                    Convert.ToBase64String(Encoding.UTF8.GetBytes(input)) + "\n";
                return SendFrameLocked(frame, ResponseWaitMilliseconds, cancellationToken) ?? string.Empty;
            }
            catch
            {
                return string.Empty;
            }
            finally
            {
                if (lockTaken)
                {
                    Monitor.Exit(serverLock);
                }
            }
        }

        // Caller must hold serverLock. Returns null on transport/timeout failure
        // and empty string when the server responded with an empty payload.
        private static string SendFrameLocked(string frame, int waitMs, CancellationToken cancellationToken)
        {
            if (!EnsureServerLocked())
            {
                return null;
            }

            // The server is strictly request/response ordered. If an earlier
            // call timed out or was cancelled before its response arrived,
            // drain that response first; if it is still running, wait briefly
            // or skip so frames never get out of sync.
            if (pendingResponse != null)
            {
                if (!pendingResponse.IsCompleted)
                {
                    try
                    {
                        if (!pendingResponse.Wait(Math.Min(waitMs, 40), cancellationToken))
                        {
                            return null;
                        }
                    }
                    catch
                    {
                        return null;
                    }
                }
                try
                {
                    pendingResponse.GetAwaiter().GetResult();
                }
                catch
                {
                }
                pendingResponse = null;
            }

            try
            {
                serverProcess.StandardInput.Write(frame);
                serverProcess.StandardInput.Flush();
                pendingResponse = serverProcess.StandardOutput.ReadLineAsync();
            }
            catch
            {
                RestartServerLocked();
                return null;
            }

            bool completed;
            try
            {
                completed = pendingResponse.Wait(waitMs, cancellationToken);
            }
            catch (OperationCanceledException)
            {
                return null;
            }
            catch
            {
                completed = false;
            }

            if (!completed)
            {
                // Do not kill the server: expensive dynamic generators finish
                // asynchronously and populate wazgo's cache for the next key.
                return null;
            }

            string response;
            try
            {
                response = pendingResponse.GetAwaiter().GetResult();
                pendingResponse = null;
            }
            catch
            {
                pendingResponse = null;
                RestartServerLocked();
                return null;
            }

            if (response == null)
            {
                RestartServerLocked();
                return null;
            }
            if (response.Length == 0)
            {
                return string.Empty;
            }
            try
            {
                return Encoding.UTF8.GetString(Convert.FromBase64String(response));
            }
            catch
            {
                RestartServerLocked();
                return null;
            }
        }

        private static bool EnsureServerLocked()
        {
            if (serverProcess != null && !serverProcess.HasExited)
            {
                return true;
            }
            return RestartServerLocked();
        }

        private static bool RestartServerLocked()
        {
            if (serverProcess != null)
            {
                try
                {
                    if (!serverProcess.HasExited)
                    {
                        serverProcess.Kill(true);
                    }
                }
                catch
                {
                }
                try
                {
                    serverProcess.Dispose();
                }
                catch
                {
                }
                serverProcess = null;
            }
            pendingResponse = null;

            string fileName = Environment.GetEnvironmentVariable("WAZGO_BIN");
            if (string.IsNullOrWhiteSpace(fileName))
            {
                fileName = "wazgo";
            }

            var startInfo = new ProcessStartInfo
            {
                FileName = fileName,
                UseShellExecute = false,
                RedirectStandardInput = true,
                RedirectStandardOutput = true,
                RedirectStandardError = true,
                CreateNoWindow = true,
                StandardOutputEncoding = Encoding.UTF8,
                StandardErrorEncoding = Encoding.UTF8,
            };
            startInfo.ArgumentList.Add("complete-server");
            startInfo.ArgumentList.Add("--shell");
            startInfo.ArgumentList.Add("powershell");

            try
            {
                serverProcess = Process.Start(startInfo);
                return serverProcess != null;
            }
            catch
            {
                serverProcess = null;
                return false;
            }
        }

        private static int GetReplacementStart(string input, PredictionContext context)
        {
            int cursor = input.Length;
            if (cursor == 0 || char.IsWhiteSpace(input[cursor - 1]))
            {
                return cursor;
            }

            int start = -1;
            Token token = context.TokenAtCursor;
            int astOffset = context.InputAst.Extent.StartOffset;
            if (token != null)
            {
                int tokenStart = token.Extent.StartOffset - astOffset;
                if (tokenStart >= 0 && tokenStart < cursor)
                {
                    start = tokenStart;
                }
            }
            else
            {
                for (int i = cursor - 1; i >= 0; i--)
                {
                    char c = input[i];
                    if (char.IsWhiteSpace(c) || c == ';' || c == '|' || c == '&' || c == '(' || c == ',')
                    {
                        break;
                    }
                    start = i;
                }
            }

            if (start < 0)
            {
                start = 0;
            }

            string typed = input.Substring(start, cursor - start);
            if (typed.StartsWith("'", StringComparison.Ordinal) || typed.StartsWith("\"", StringComparison.Ordinal))
            {
                start++;
            }
            return start;
        }

        private static string QuoteCompletion(string value, string typedPrefix)
        {
            bool startsSingleQuoted = typedPrefix.StartsWith("'", StringComparison.Ordinal);
            bool startsDoubleQuoted = typedPrefix.StartsWith("\"", StringComparison.Ordinal);
            if (!startsSingleQuoted && !startsDoubleQuoted &&
                value.StartsWith("$env:", StringComparison.OrdinalIgnoreCase) &&
                value.IndexOfAny(new[] { ' ', '\t', '\r', '\n', '\'', '"' }) < 0)
            {
                return value;
            }
            const string specialChars = " \t\r\n'`$&(){};,|<>\"";
            bool needsQuote = value.IndexOfAny(specialChars.ToCharArray()) >= 0 ||
                value.StartsWith("#", StringComparison.Ordinal) ||
                value.StartsWith("@", StringComparison.Ordinal);

            if ((startsSingleQuoted || startsDoubleQuoted || needsQuote) &&
                (value.StartsWith("~/", StringComparison.Ordinal) || value.StartsWith("~\\", StringComparison.Ordinal)))
            {
                value = Path.Combine(Environment.GetFolderPath(Environment.SpecialFolder.UserProfile), value.Substring(2));
            }

            if (startsSingleQuoted || (!startsDoubleQuoted && needsQuote))
            {
                return "'" + value.Replace("'", "''") + "'";
            }
            if (startsDoubleQuoted)
            {
                string escaped = value.Replace("`", "``").Replace("\"", "`\"").Replace("$", "`$");
                return "\"" + escaped + "\"";
            }
            return value;
        }

        public bool CanAcceptFeedback(PredictionClient client, PredictorFeedbackKind feedback) => false;
        public void OnSuggestionDisplayed(PredictionClient client, uint session, int countOrIndex) { }
        public void OnSuggestionAccepted(PredictionClient client, uint session, string acceptedSuggestion) { }
        public void OnCommandLineAccepted(PredictionClient client, IReadOnlyList<string> history) { }
        public void OnCommandLineExecuted(PredictionClient client, string commandLine, bool success) { }
    }
}
