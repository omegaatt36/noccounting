package main

import (
	"context"
	"fmt"
	"log/slog"
	"os"
	"time"

	"github.com/omegaatt36/noccounting/internal/app"
	"github.com/omegaatt36/noccounting/internal/app/bot"
	"github.com/omegaatt36/noccounting/internal/app/webapp"
	"github.com/omegaatt36/noccounting/internal/repository/exchangerate"
	"github.com/omegaatt36/noccounting/internal/repository/llm"
	"github.com/omegaatt36/noccounting/internal/repository/statedir"
	"github.com/omegaatt36/noccounting/internal/repository/trek"
	userrepo "github.com/omegaatt36/noccounting/internal/repository/user"
	"github.com/omegaatt36/noccounting/internal/service/expense"
	"github.com/omegaatt36/noccounting/internal/service/trip"
	"github.com/omegaatt36/noccounting/internal/service/user"
)

func env(key, fallback string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return fallback
}

func envRequired(key string) (string, error) {
	v := os.Getenv(key)
	if v == "" {
		return "", fmt.Errorf("required environment variable not set: %s", key)
	}
	return v, nil
}

func newUserRepo(mapping string) (repo *userrepo.Repo, err error) {
	defer func() {
		recovered := recover()
		if recovered == nil {
			return
		}
		repo = nil
		if parseErr, ok := recovered.(error); ok {
			err = fmt.Errorf("invalid USER_MAPPING: %w", parseErr)
			return
		}
		err = fmt.Errorf("invalid USER_MAPPING: %v", recovered)
	}()

	return userrepo.NewRepo(mapping), nil
}

// openState is nil without a directory, and also when it cannot be used: the bot
// is worth more running without its memory than not running.
func openState(ctx context.Context, path string) bot.StateFiles {
	if path == "" {
		slog.InfoContext(ctx, "STATE_DIR is not set; a restart forgets the receipts that are not filed yet")
		return nil
	}
	dir, err := statedir.Open(path)
	if err != nil {
		slog.ErrorContext(ctx, "cannot use STATE_DIR; a restart forgets the receipts that are not filed yet", "error", err)
		return nil
	}
	return dir
}

// reachTREK logs in and logs the trips there are. It fails only for an account
// TREK refuses: a TREK that does not answer yet leaves the process running, with
// /ready at 503 until it does, rather than restarting it over and over.
func reachTREK(ctx context.Context, client *trek.Client) error {
	if err := client.Start(ctx); err != nil {
		if trek.Refused(err) {
			return fmt.Errorf("starting the TREK client: %w", err)
		}
		slog.WarnContext(ctx, "TREK does not answer yet; starting without it", "error", err)
		return nil
	}

	trips, err := client.ListTrips(ctx)
	if err != nil {
		slog.WarnContext(ctx, "could not list the TREK trips; starting without them", "error", err)
		return nil
	}
	if len(trips) == 0 {
		slog.WarnContext(ctx, "the TREK service account is on no trip noccounting can use; add it to a trip in TREK and the bot will offer it")
	}
	for _, available := range trips {
		slog.InfoContext(ctx, "the TREK service account is on a trip", "trip_id", available.ID, "title", available.Title, "currency", available.Currency)
	}
	return nil
}

func main() {
	if len(os.Args) > 1 && os.Args[1] == "healthcheck" {
		if err := healthcheck(context.Background(), "http://127.0.0.1:"+env("PORT", "8080")+"/ready"); err != nil {
			fmt.Fprintln(os.Stderr, "unhealthy:", err)
			os.Exit(1)
		}
		return
	}

	telegramToken, err := envRequired("TELEGRAM_BOT_TOKEN")
	if err != nil {
		slog.Error("failed to get TELEGRAM_BOT_TOKEN", "error", err)
		os.Exit(1)
	}

	userMapping := env("USER_MAPPING", "")
	port := env("PORT", "8080")
	webAppURL := env("WEBAPP_URL", "")
	botConfig := bot.Config{
		Token:              telegramToken,
		WebAppURL:          webAppURL,
		Poller:             env("POLLER", bot.PollerLongPolling),
		WebhookPublicURL:   env("WEBHOOK_PUBLIC_URL", ""),
		WebhookListen:      env("WEBHOOK_LISTEN", ""),
		WebhookSecretToken: env("WEBHOOK_SECRET_TOKEN", ""),
	}
	stateDir := env("STATE_DIR", "")
	logLevel := env("LOG_LEVEL", "info")
	llmAPIKey := env("LLM_API_KEY", "")
	llmBaseURL := env("LLM_BASE_URL", "")
	llmModel := env("LLM_MODEL", "gemini-helium")
	llmReasoningEffort := env("LLM_REASONING_EFFORT", "")
	devMode := os.Getenv("DEV_MODE") == "true"

	app.App{Main: func(ctx context.Context) error {
		lvl := slog.LevelInfo
		if err := lvl.UnmarshalText([]byte(logLevel)); err != nil {
			slog.WarnContext(ctx, "invalid LOG_LEVEL, falling back to info", "value", logLevel, "error", err)
		}
		slog.SetDefault(slog.New(slog.NewTextHandler(os.Stdout, &slog.HandlerOptions{Level: lvl})))

		trekConfig, err := trek.ConfigFromEnv()
		if err != nil {
			return fmt.Errorf("reading the TREK credential: %w", err)
		}

		userRepo, err := newUserRepo(userMapping)
		if err != nil {
			return err
		}
		userService := user.NewService(userRepo)

		trekClient := trek.NewClient(trekConfig)
		if err := reachTREK(ctx, trekClient); err != nil {
			return err
		}

		rateFetcher := exchangerate.NewFinMindClient()

		accountingRepo := trek.NewRepo(trekClient, rateFetcher)
		tripService := trip.NewService(trekClient)

		var analyzer expense.ReceiptAnalyzer
		if llmAPIKey != "" && llmBaseURL != "" {
			analyzer = llm.NewAnalyzer(llmBaseURL, llmAPIKey, llmModel).WithReasoningEffort(llmReasoningEffort)
		}

		expenseService := expense.NewService(accountingRepo, rateFetcher, analyzer)

		server, err := webapp.NewServer(userService, expenseService, tripService, port, telegramToken, devMode)
		if err != nil {
			return fmt.Errorf("failed to create server: %w", err)
		}
		if err := server.Start(); err != nil {
			return fmt.Errorf("failed to start server: %w", err)
		}

		botConfig.State = openState(ctx, stateDir)
		telegramBot, err := bot.New(botConfig, userService, expenseService, tripService)
		if err != nil {
			return fmt.Errorf("failed to create bot: %w", err)
		}
		if err := telegramBot.Start(); err != nil {
			return fmt.Errorf("failed to start bot: %w", err)
		}

		<-ctx.Done()

		telegramBot.Stop()

		shutdownCtx, shutdownCancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer shutdownCancel()
		return server.Shutdown(shutdownCtx)
	}}.Run()
}
