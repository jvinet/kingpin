package github

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"
)

// Discussion is everything people wrote on a pull request.
type Discussion struct {
	Reviews  []Remark // every review; its summary is the Body
	Threads  []Thread
	Comments []Remark // the conversation's
	Opinions []Remark // each reviewer's latest approval or request for changes; a dismissed review is left out
}

// Remark is one thing a person wrote: a review, a review comment or a
// conversation comment.
type Remark struct {
	ID          string    `json:"id"`
	URL         string    `json:"url"`
	Body        string    `json:"body"`
	State       string    `json:"state"` // a review's state (APPROVED, CHANGES_REQUESTED, COMMENTED, DISMISSED, PENDING) or a thread comment's (SUBMITTED, PENDING while in a draft review); empty for a conversation comment
	Minimized   bool      `json:"isMinimized"`
	Association string    `json:"authorAssociation"`
	Mine        bool      `json:"viewerDidAuthor"`
	At          time.Time `json:"at"`     // when others could first see it: a review's submittedAt or a comment's publishedAt; zero while draft
	Author      *Author   `json:"author"` // nil when the account was deleted
}

// Author is who wrote a Remark.
type Author struct {
	Type  string `json:"__typename"` // User, Bot, …
	Login string `json:"login"`
}

// Thread is a review thread on a pull request's diff.
type Thread struct {
	ID       string
	Resolved bool
	Outdated bool
	Path     string
	Line     int // 0 when GitHub gives none, as it does for an outdated thread
	Comments []Remark
}

const threadCommentFragment = `fragment threadComment on PullRequestReviewComment {
  id url body state isMinimized authorAssociation viewerDidAuthor at: publishedAt author { __typename login }
}`

const discussionQuery = `query($owner: String!, $name: String!, $number: Int!,
  $reviews: Boolean!, $reviewsAfter: String, $threads: Boolean!, $threadsAfter: String,
  $comments: Boolean!, $commentsAfter: String, $opinions: Boolean!, $opinionsAfter: String) {
  repository(owner: $owner, name: $name) {
    pullRequest(number: $number) {
      reviews(first: 100, after: $reviewsAfter) @include(if: $reviews) {
        pageInfo { hasNextPage endCursor }
        nodes { ...review }
      }
      reviewThreads(first: 100, after: $threadsAfter) @include(if: $threads) {
        pageInfo { hasNextPage endCursor }
        nodes {
          id isResolved isOutdated path line
          comments(first: 100) { pageInfo { hasNextPage endCursor } nodes { ...threadComment } }
        }
      }
      comments(first: 100, after: $commentsAfter) @include(if: $comments) {
        pageInfo { hasNextPage endCursor }
        nodes { id url body isMinimized authorAssociation viewerDidAuthor at: publishedAt author { __typename login } }
      }
      latestOpinionatedReviews(first: 100, after: $opinionsAfter) @include(if: $opinions) {
        pageInfo { hasNextPage endCursor }
        nodes { ...review }
      }
    }
  }
}
fragment review on PullRequestReview {
  id url body state isMinimized authorAssociation viewerDidAuthor at: submittedAt author { __typename login }
}
` + threadCommentFragment

const threadCommentsQuery = `query($id: ID!, $after: String) {
  node(id: $id) {
    ... on PullRequestReviewThread {
      comments(first: 100, after: $after) { pageInfo { hasNextPage endCursor } nodes { ...threadComment } }
    }
  }
}
` + threadCommentFragment

type pageInfo struct {
	HasNextPage bool   `json:"hasNextPage"`
	EndCursor   string `json:"endCursor"`
}

type connection[T any] struct {
	PageInfo pageInfo `json:"pageInfo"`
	Nodes    []T      `json:"nodes"`
}

type wireThread struct {
	ID       string             `json:"id"`
	Resolved bool               `json:"isResolved"`
	Outdated bool               `json:"isOutdated"`
	Path     string             `json:"path"`
	Line     int                `json:"line"`
	Comments connection[Remark] `json:"comments"`
}

type discussionResponse struct {
	Data struct {
		Repository *struct {
			PullRequest *struct {
				Reviews                  connection[Remark]     `json:"reviews"`
				ReviewThreads            connection[wireThread] `json:"reviewThreads"`
				Comments                 connection[Remark]     `json:"comments"`
				LatestOpinionatedReviews connection[Remark]     `json:"latestOpinionatedReviews"`
			} `json:"pullRequest"`
		} `json:"repository"`
	} `json:"data"`
}

type threadCommentsResponse struct {
	Data struct {
		Node struct {
			Comments connection[Remark] `json:"comments"`
		} `json:"node"`
	} `json:"data"`
}

// listState is what the next call asks for one of the four lists: whether it
// still has pages, and the cursor to read the next one from.
type listState struct {
	active    bool
	cursor    string
	hasCursor bool
}

func (p *listState) addArgs(prefix string, args []string) []string {
	args = append(args, "-F", fmt.Sprintf("%s=%t", prefix, p.active))
	if p.hasCursor {
		args = append(args, "-f", prefix+"After="+p.cursor)
	} else {
		args = append(args, "-F", prefix+"After=null")
	}
	return args
}

func (p *listState) update(info pageInfo) {
	p.active = info.HasNextPage
	p.hasCursor = info.HasNextPage
	p.cursor = info.EndCursor
}

// graphql runs gh api graphql and decodes its JSON answer into v. On failure
// the error names only `gh api graphql`, not the query that follows it.
func graphql(ctx context.Context, v any, fields ...string) error {
	args := append([]string{"api", "graphql"}, fields...)
	out, err := gh(ctx, "", args...)
	if err != nil {
		var ge *Error
		if errors.As(err, &ge) {
			ge.Args = []string{"api", "graphql"}
		}
		return err
	}
	if err := json.Unmarshal(out, v); err != nil {
		return fmt.Errorf("gh api graphql: %w", err)
	}
	return nil
}

type pendingThread struct {
	index  int
	id     string
	cursor string
}

// Discussion reads everything people wrote on a pull request: every review,
// review thread and conversation comment, and each reviewer's latest opinion.
// A call reads a page of each list that has more, and cost 1 of the 5,000
// points an hour GitHub allows when measured on 2026-12-16.
func (c *Client) Discussion(ctx context.Context, n int) (Discussion, error) {
	owner, name, _ := strings.Cut(c.Slug, "/")
	reviews := listState{active: true}
	threads := listState{active: true}
	comments := listState{active: true}
	opinions := listState{active: true}
	var d Discussion
	var pending []pendingThread

	for {
		args := []string{
			"-f", "query=" + discussionQuery,
			"-f", "owner=" + owner,
			"-f", "name=" + name,
			"-F", "number=" + strconv.Itoa(n),
		}
		args = reviews.addArgs("reviews", args)
		args = threads.addArgs("threads", args)
		args = comments.addArgs("comments", args)
		args = opinions.addArgs("opinions", args)

		var data discussionResponse
		if err := graphql(ctx, &data, args...); err != nil {
			return Discussion{}, err
		}
		if data.Data.Repository == nil || data.Data.Repository.PullRequest == nil {
			return Discussion{}, fmt.Errorf("%s#%d: no pull request", c.Slug, n)
		}
		pr := data.Data.Repository.PullRequest

		if reviews.active {
			d.Reviews = append(d.Reviews, pr.Reviews.Nodes...)
			reviews.update(pr.Reviews.PageInfo)
		}
		if threads.active {
			for _, wt := range pr.ReviewThreads.Nodes {
				d.Threads = append(d.Threads, Thread{
					ID:       wt.ID,
					Resolved: wt.Resolved,
					Outdated: wt.Outdated,
					Path:     wt.Path,
					Line:     wt.Line,
					Comments: wt.Comments.Nodes,
				})
				if wt.Comments.PageInfo.HasNextPage {
					pending = append(pending, pendingThread{
						index:  len(d.Threads) - 1,
						id:     wt.ID,
						cursor: wt.Comments.PageInfo.EndCursor,
					})
				}
			}
			threads.update(pr.ReviewThreads.PageInfo)
		}
		if comments.active {
			d.Comments = append(d.Comments, pr.Comments.Nodes...)
			comments.update(pr.Comments.PageInfo)
		}
		if opinions.active {
			d.Opinions = append(d.Opinions, pr.LatestOpinionatedReviews.Nodes...)
			opinions.update(pr.LatestOpinionatedReviews.PageInfo)
		}

		if !reviews.active && !threads.active && !comments.active && !opinions.active {
			break
		}
	}

	for _, p := range pending {
		after := p.cursor
		for {
			args := []string{
				"-f", "query=" + threadCommentsQuery,
				"-f", "id=" + p.id,
				"-f", "after=" + after,
			}
			var data threadCommentsResponse
			if err := graphql(ctx, &data, args...); err != nil {
				return Discussion{}, err
			}
			page := data.Data.Node.Comments
			d.Threads[p.index].Comments = append(d.Threads[p.index].Comments, page.Nodes...)
			if !page.PageInfo.HasNextPage {
				break
			}
			after = page.PageInfo.EndCursor
		}
	}
	return d, nil
}
