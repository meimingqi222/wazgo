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
        private static int busy;
        private static Process serverProcess;
        private static Task<string> pendingResponse;

        public Guid Id => PredictorId;
        public string Name => "wazgo";
        public string Description => "wazgo spec-driven completion predictions";

        public SuggestionPackage GetSuggestion(PredictionClient client, PredictionContext context, CancellationToken cancellationToken)
        {
            string input = context.InputAst.Extent.Text;
            if (string.IsNullOrWhiteSpace(input))
            {
                return default(SuggestionPackage);
            }

            // PSReadLine may call predictors for every keystroke. wazgo itself is
            // fast, but a previous process can still be outstanding on a cold or
            // network-backed completion; skip overlapping calls instead of
            // accumulating processes.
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
            string output = RunWazgoComplete(input, cwd, cancellationToken);
            if (string.IsNullOrEmpty(output) || cancellationToken.IsCancellationRequested)
            {
                return default(SuggestionPackage);
            }

            int replacementStart = GetReplacementStart(input, context);
            string typedPrefix = input.Substring(replacementStart);
            var suggestions = new List<PredictiveSuggestion>(MaxSuggestions);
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
                    if (string.Equals(input, suggestion, StringComparison.Ordinal))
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

        private static string RunWazgoComplete(string input, string cwd, CancellationToken cancellationToken)
        {
            if (!EnsureServer())
            {
                return string.Empty;
            }

            // The server is strictly request/response ordered. If PowerShell
            // cancelled the previous prediction before its response arrived,
            // drain that response first; if it is still running, skip this key
            // and let the server finish/cache that work in the background.
            if (pendingResponse != null)
            {
                if (!pendingResponse.IsCompleted)
                {
                    return string.Empty;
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
                string frame = Convert.ToBase64String(Encoding.UTF8.GetBytes(cwd ?? string.Empty)) + "\t" +
                    Convert.ToBase64String(Encoding.UTF8.GetBytes(input)) + "\n";
                serverProcess.StandardInput.Write(frame);
                serverProcess.StandardInput.Flush();
                pendingResponse = serverProcess.StandardOutput.ReadLineAsync();
            }
            catch
            {
                RestartServer();
                return string.Empty;
            }

            bool completed;
            try
            {
                completed = pendingResponse.Wait(ResponseWaitMilliseconds, cancellationToken);
            }
            catch (OperationCanceledException)
            {
                return string.Empty;
            }
            catch
            {
                completed = false;
            }

            if (!completed)
            {
                // Do not kill the server: expensive dynamic generators finish
                // asynchronously and populate wazgo's cache for the next key.
                return string.Empty;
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
                RestartServer();
                return string.Empty;
            }

            if (string.IsNullOrEmpty(response))
            {
                return string.Empty;
            }
            try
            {
                return Encoding.UTF8.GetString(Convert.FromBase64String(response));
            }
            catch
            {
                RestartServer();
                return string.Empty;
            }
        }

        private static bool EnsureServer()
        {
            if (serverProcess != null && !serverProcess.HasExited)
            {
                return true;
            }
            return RestartServer();
        }

        private static bool RestartServer()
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
            if (token != null && token.Extent.StartOffset >= 0 && token.Extent.StartOffset < cursor)
            {
                start = token.Extent.StartOffset;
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
