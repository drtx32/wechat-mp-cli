package cmd

import (
	"fmt"
	"time"

	"github.com/spf13/cobra"
)

var analyticsCmd = &cobra.Command{
	Use:   "analytics",
	Short: "Read WeChat analytics data",
}

var analyticsArticleCmd = &cobra.Command{
	Use:   "article",
	Short: "Read article analytics data",
}

var analyticsUserCmd = &cobra.Command{
	Use:   "user",
	Short: "Read user analytics data",
}

var analyticsMessageCmd = &cobra.Command{
	Use:   "message",
	Short: "Read aggregate incoming-message statistics (not message contents)",
}

var analyticsAPICmd = &cobra.Command{
	Use:   "api",
	Short: "Read passive-reply API statistics",
}

type analyticsWindow struct {
	days                    int
	endNoLaterThanYesterday bool
}

type analyticsOptions struct {
	account   string
	beginDate string
	endDate   string
}

func init() {
	addAnalyticsCommand(analyticsArticleCmd, "summary", "Get daily article summary", "/datacube/getarticlesummary")
	addAnalyticsCommand(analyticsArticleCmd, "total", "Get article total detail", "/datacube/getarticletotal")
	addAnalyticsCommand(analyticsArticleCmd, "read", "Get article read data", "/datacube/getuserread")
	addAnalyticsCommand(analyticsArticleCmd, "read-hour", "Get hourly article read data", "/datacube/getuserreadhour")
	addAnalyticsCommand(analyticsArticleCmd, "share", "Get article share data", "/datacube/getusershare")
	addAnalyticsCommand(analyticsArticleCmd, "share-hour", "Get hourly article share data", "/datacube/getusersharehour")
	addAnalyticsCommand(analyticsArticleCmd, "published-read", "Get published content daily read data", "/datacube/getarticleread")
	addAnalyticsCommand(analyticsArticleCmd, "published-share", "Get published content daily share data", "/datacube/getarticleshare")
	addAnalyticsCommand(analyticsArticleCmd, "published-summary", "Get published content summary data", "/datacube/getbizsummary")
	addAnalyticsCommand(analyticsArticleCmd, "published-detail", "Get published content detail data", "/datacube/getarticletotaldetail")

	addAnalyticsCommand(analyticsUserCmd, "summary", "Get user summary data", "/datacube/getusersummary")
	addAnalyticsCommand(analyticsUserCmd, "cumulate", "Get cumulative user data", "/datacube/getusercumulate")

	// WeChat's current wedata docs specify a single reference date for the
	// weekly/monthly message totals; the returned bucket is still weekly/monthly.
	addAnalyticsWindowCommand(analyticsMessageCmd, "summary", "Get daily incoming-message summary", "/datacube/getupstreammsg", analyticsWindow{days: 7, endNoLaterThanYesterday: true})
	addAnalyticsWindowCommand(analyticsMessageCmd, "hour", "Get hourly incoming-message statistics", "/datacube/getupstreammsghour", analyticsWindow{days: 1})
	addAnalyticsWindowCommand(analyticsMessageCmd, "week", "Get weekly incoming-message statistics for a reference date", "/datacube/getupstreammsgweek", analyticsWindow{days: 1})
	addAnalyticsWindowCommand(analyticsMessageCmd, "month", "Get monthly incoming-message statistics for a reference date", "/datacube/getupstreammsgmonth", analyticsWindow{days: 1})
	addAnalyticsWindowCommand(analyticsMessageCmd, "distribution", "Get daily distribution of incoming-message counts", "/datacube/getupstreammsgdist", analyticsWindow{days: 15})
	addAnalyticsWindowCommand(analyticsMessageCmd, "distribution-week", "Get weekly distribution of incoming-message counts", "/datacube/getupstreammsgdistweek", analyticsWindow{days: 15})
	addAnalyticsWindowCommand(analyticsMessageCmd, "distribution-month", "Get monthly distribution of incoming-message counts", "/datacube/getupstreammsgdistmonth", analyticsWindow{days: 15})

	addAnalyticsWindowCommand(analyticsAPICmd, "summary", "Get daily passive-reply success, failure and latency statistics", "/datacube/getinterfacesummary", analyticsWindow{days: 30})
	addAnalyticsWindowCommand(analyticsAPICmd, "summary-hour", "Get hourly passive-reply success, failure and latency statistics", "/datacube/getinterfacesummaryhour", analyticsWindow{days: 1})

	analyticsCmd.AddCommand(analyticsArticleCmd, analyticsUserCmd, analyticsMessageCmd, analyticsAPICmd)
	rootCmd.AddCommand(analyticsCmd)
}

func addAnalyticsCommand(parent *cobra.Command, name, short, path string) {
	addAnalyticsWindowCommand(parent, name, short, path, analyticsWindow{})
}

func addAnalyticsWindowCommand(parent *cobra.Command, name, short, path string, window analyticsWindow) {
	opts := &analyticsOptions{}
	cmd := readCommand(&cobra.Command{
		Use:   name,
		Short: short,
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := window.validate(opts.beginDate, opts.endDate, time.Now()); err != nil {
				return fail(ExitBadArgs, "E_VALIDATION", err.Error(), false)
			}
			cfg, account, token, err := accessToken(opts.account)
			if err != nil {
				return fail(ExitBadArgs, "E_CONFIG", err.Error(), false)
			}
			client, err := apiClientFor(cfg, account)
			if err != nil {
				return handleError(err)
			}
			res, err := client.DataCube(apiCtx(), token, path, opts.beginDate, opts.endDate)
			if err != nil {
				return handleError(err)
			}
			res["account"] = account.Alias
			res["begin_date"] = opts.beginDate
			res["end_date"] = opts.endDate
			return printData(res)
		},
	}, "analytics")
	cmd.Flags().StringVar(&opts.account, "account", "", "Account alias; defaults to configured default")
	cmd.Flags().StringVar(&opts.beginDate, "begin-date", "", "Begin date in YYYY-MM-DD")
	endHelp := "End date in YYYY-MM-DD"
	if window.days == 1 {
		endHelp += "; must equal --begin-date"
	} else if window.days > 1 {
		endHelp += fmt.Sprintf("; at most %d calendar dates including both endpoints", window.days)
	}
	if window.endNoLaterThanYesterday {
		endHelp += ", no later than yesterday (China time)"
	}
	cmd.Flags().StringVar(&opts.endDate, "end-date", "", endHelp)
	parent.AddCommand(cmd)
}

func (w analyticsWindow) validate(beginDate, endDate string, now time.Time) error {
	if err := validateDateRange(beginDate, endDate); err != nil || w.days == 0 {
		return err
	}
	begin, _ := time.Parse(time.DateOnly, beginDate)
	end, _ := time.Parse(time.DateOnly, endDate)
	if begin.Format(time.DateOnly) != beginDate || end.Format(time.DateOnly) != endDate {
		return fmt.Errorf("dates must use the YYYY-MM-DD form")
	}
	if end.After(begin.AddDate(0, 0, w.days-1)) {
		if w.days == 1 {
			return fmt.Errorf("--end-date must equal --begin-date for this endpoint")
		}
		return fmt.Errorf("date range must include at most %d calendar dates", w.days)
	}
	if w.endNoLaterThanYesterday {
		todayCN := now.In(time.FixedZone("UTC+8", 8*60*60)).Format(time.DateOnly)
		if endDate >= todayCN {
			return fmt.Errorf("--end-date must be no later than yesterday in China time")
		}
	}
	return nil
}

func validateDateRange(beginDate, endDate string) error {
	if err := required(beginDate, "--begin-date"); err != nil {
		return err
	}
	if err := required(endDate, "--end-date"); err != nil {
		return err
	}
	begin, err := time.Parse("2006-01-02", beginDate)
	if err != nil {
		return err
	}
	end, err := time.Parse("2006-01-02", endDate)
	if err != nil {
		return err
	}
	if end.Before(begin) {
		return errEndBeforeBegin
	}
	return nil
}

var errEndBeforeBegin = &dateRangeError{}

type dateRangeError struct{}

func (e *dateRangeError) Error() string {
	return "--end-date must be on or after --begin-date"
}
